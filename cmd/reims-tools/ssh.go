package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type endpoint struct {
	port                  int
	user, identity, known string
}

func (e endpoint) args() ([]string, error) {
	if e.port < 1024 || e.port > 65535 || !regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`).MatchString(e.user) || e.user == "root" {
		return nil, errors.New("specify an unprivileged -user and forwarded -port (1024 to 65535)")
	}
	for _, p := range []string{e.identity, e.known} {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "\r\n\x00\"%$~") {
			return nil, errors.New("use absolute literal paths for -identity and -known-hosts")
		}
		if f, err := os.Stat(p); err != nil || !f.Mode().IsRegular() {
			return nil, errors.New("missing identity or known-hosts file")
		}
	}
	return []string{"-F", "none", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no", "-o", "GlobalKnownHostsFile=none", "-o", `UserKnownHostsFile="` + filepath.ToSlash(e.known) + `"`, "-i", e.identity, "-p", strconv.Itoa(e.port), e.user + "@127.0.0.1"}, nil
}

const dir = `set -eu
umask 077
d="$HOME/.local/lib/reims-guest"
test ! -L "$d"
`
const owned = `cd "$d"
test -f .reims-v1 && test ! -L .reims-v1 || exit 77
`

// Detection distinguishes a verified absence from authentication or transport errors.
const detect = `if test ! -e "$d"; then exit 70; fi
` + owned + `test -f agent && test ! -L agent && test -x agent || exit 78
`
const fresh = `mkdir -p "$HOME/.local/lib"
mkdir "$d"
touch "$d/.reims-v1"
`
const upload = owned + `tmp=$(mktemp ./upload.XXXXXXXX)
trap 'rm -f -- "$tmp"' EXIT
cat > "$tmp"
test "$(sha256sum "$tmp" | cut -d' ' -f1)" = HASH
chmod 700 "$tmp"
test "$("$tmp" version)" = VERSION
if test -f agent; then cp -p -- agent "$tmp.old"; mv -fT -- "$tmp.old" previous; fi
mv -fT -- "$tmp" agent
`
const install = `if mkdir -p "$HOME/.local/lib" && mkdir "$d" 2>/dev/null; then touch "$d/.reims-v1"; fi
` + upload

func installed(ctx context.Context, args []string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, "ssh", append(args, dir+detect)...).Run()
	if err == nil {
		return true, nil
	}
	var status *exec.ExitError
	if errors.As(err, &status) && status.ExitCode() == 70 && ctx.Err() == nil {
		return false, nil
	}
	return false, fmt.Errorf("detection failed (check authentication, permissions and installation): %w", err)
}

const rollback = owned + `test -f previous && test ! -L previous || exit 78
mv -fT -- previous agent`
const uninstall = owned + `for path in ./* ./.[!.]* ./..?*; do
  if test -e "$path" || test -L "$path"; then
    case "$path" in ./agent|./previous|./allow-clipboard|./allow-time|./allow-poweroff|./allow-resize|./allow-drop|./.reims-v1) ;; *) exit 79 ;; esac
  fi
done
rm -f -- agent previous allow-clipboard allow-time allow-poweroff allow-resize allow-drop
rm -f -- .reims-v1
rmdir -- "$d" || { touch .reims-v1; exit 79; }`

func manage(ctx context.Context, args []string, op, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var input io.Reader
	var script string
	switch op {
	case "install", "ensure":
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 {
			return errors.New("invalid guest executable")
		}
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return err
		}
		if _, err = f.Seek(0, 0); err != nil {
			return err
		}
		setup := install
		if op == "ensure" {
			setup = fresh + upload
		}
		script = strings.NewReplacer("HASH", fmt.Sprintf("%x", h.Sum(nil)), "VERSION", version).Replace(setup)
		input = f
	case "uninstall":
		script = uninstall
	case "rollback":
		script = rollback
	default:
		return errors.New("unknown management operation")
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, dir+script)...)
	cmd.Stdin = input
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed (check authentication, version and installation ownership): %w", op, err)
	}
	return nil
}
