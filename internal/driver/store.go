package driver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"reims-linux/internal/poc"
)

type Driver struct {
	windowCapture   sync.Mutex
	panel           panelTasks
	root            string
	services        Services
	mu              operationMutex
	unlock          func() error
	remove          func(string) error
	rename          func(string, string) error
	validateRuntime func(*poc.Config) error
}

var safeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
var reserved = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
var errDetached = errors.New("VM is detached; its retained files cannot be adopted automatically")

// Open accepts only the host handshake's private dataDir. Never import existing
// PoC folders or caller-selected directories. The OS lock releases on a crash.
func Open(dataDir string, services Services) (*Driver, error) {
	if !filepath.IsAbs(dataDir) {
		return nil, fmt.Errorf("handshake dataDir must be absolute")
	}
	if services.Host == nil || services.Authority == "" || services.Dial == nil {
		return nil, fmt.Errorf("host process authority and local QMP transport required")
	}
	services.defaults()
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return nil, err
	}
	if err := secureDirectory(canonical); err != nil {
		return nil, err
	}
	root := filepath.Join(canonical, "vms")
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := plainDir(root); err != nil {
		return nil, err
	}
	unlock, err := lockInstance(filepath.Join(canonical, "instance.lock"))
	if err != nil {
		return nil, err
	}
	return &Driver{root: root, services: services, unlock: unlock, remove: os.Remove, rename: os.Rename, validateRuntime: (*poc.Config).Validate}, nil
}
func (d *Driver) Close() error {
	d.panel.close()
	if d.unlock != nil {
		return d.unlock()
	}
	return nil
}
func validName(name string) error {
	if !safeName.MatchString(name) || reserved.MatchString(name) {
		return fmt.Errorf("name must use 1–48 lowercase ASCII letters, digits, underscores or hyphens; Windows device names are forbidden")
	}
	return nil
}
func plainDir(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe directory %s", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(path), filepath.Clean(real)) {
		return fmt.Errorf("redirected directory %s", path)
	}
	return nil
}
func plainFile(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("unsafe file %s", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(path), filepath.Clean(real)) {
		return fmt.Errorf("redirected file %s", path)
	}
	return nil
}
func (d *Driver) dir(name string) (string, error) {
	if err := validName(name); err != nil {
		return "", err
	}
	if err := plainDir(d.root); err != nil {
		return "", err
	}
	return filepath.Join(d.root, name), nil
}
func (d *Driver) load(name string) (Record, error) {
	var r Record
	dir, err := d.dir(name)
	if err != nil {
		return r, err
	}
	if err := plainDir(dir); err != nil {
		return r, err
	}
	path := filepath.Join(dir, "driver.json")
	if err := poc.CheckWritableFile(path); err != nil {
		return r, err
	}
	f, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return r, fmt.Errorf("invalid registry trailing data")
	}
	if r.Version != 1 || r.DriverID != ID || r.Name != name || len(r.Token) != 32 {
		return r, fmt.Errorf("foreign or corrupt VM registry")
	}
	if r.Lease != nil && r.Lease.Socket != filepath.Join(dir, "qmp.sock") {
		return r, fmt.Errorf("foreign QMP socket in registry")
	}
	if r.Lease != nil && r.Lease.DisplayName != "" && r.Lease.DisplayName != displayName(name) {
		return r, fmt.Errorf("foreign SDL display name in registry")
	}
	b, err := os.ReadFile(filepath.Join(dir, ".reims-linux-owner"))
	if err != nil || string(b) != r.Token {
		return r, fmt.Errorf("VM ownership token mismatch")
	}
	if err := poc.CheckWritableFile(filepath.Join(dir, ".reims-linux-owner")); err != nil {
		return r, err
	}
	marker := filepath.Join(dir, ".reims-go-driver")
	if err := plainFile(marker); err == nil {
		b, err := os.ReadFile(marker)
		if err != nil || strings.TrimSpace(string(b)) != ID {
			return r, fmt.Errorf("foreign host owner marker")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return r, err
	}
	if r.Detached {
		return r, errDetached
	}
	return r, nil
}
func (d *Driver) save(r Record) error {
	dir, err := d.dir(r.Name)
	if err != nil {
		return err
	}
	if err := plainDir(dir); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	target := filepath.Join(dir, "driver.json")
	if err := plainFile(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(dir, ".registry-*.pending")
	if err != nil {
		return err
	}
	pending := f.Name()
	defer os.Remove(pending)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	finish := d.savingInventory(r)
	published := false
	defer func() { finish(published) }()
	if err := d.rename(pending, target); err != nil {
		return err
	}
	published = true
	return nil
}
func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
