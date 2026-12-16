package share

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reims-linux/internal/testutil"
)

type fixture struct {
	base, guest, rw, ro string
	client              *http.Client
}

func start(t *testing.T) fixture {
	t.Helper()
	dir := testutil.TempDir(t)
	keys := filepath.Join(dir, "private")
	if err := Pair(keys, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	x := fixture{guest: filepath.Join(keys, "guest"), rw: filepath.Join(dir, "读写"), ro: filepath.Join(dir, "outside")}
	for _, d := range []string{x.rw, x.ro} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(x.ro, "file"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	srv, closeRoots, err := server(keys, []Folder{{"读 only", x.ro, false}, {"rw", x.rw, true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeRoots)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	x.base = "https://" + ln.Addr().String()
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() {
		if err := srv.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
		if err := <-done; err != http.ErrServerClosed {
			t.Error(err)
		}
	})
	cfg, err := credentials(x.guest, false)
	if err != nil {
		t.Fatal(err)
	}
	x.client = &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 15 * time.Second}
	t.Cleanup(x.client.CloseIdleConnections)
	return x
}

func (x fixture) check(t *testing.T, method, path string, code int, headers ...string) string {
	t.Helper()
	var body io.Reader
	if method == "PUT" {
		body = strings.NewReader("payload")
	}
	r, err := http.NewRequest(method, x.base+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	resp, err := x.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != code {
		t.Fatalf("%s %s got %d %q wanted %d: %v", method, path, resp.StatusCode, b, code, err)
	}
	if resp.TLS.Version != tls.VersionTLS13 {
		t.Fatal("wrong TLS version")
	}
	return string(b)
}

func TestPairing(t *testing.T) {
	x := start(t)
	x.check(t, "OPTIONS", "/", 204)
	other := filepath.Join(t.TempDir(), "other")
	if err := Pair(other, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := Pair(other, "127.0.0.1"); err == nil {
		t.Fatal("overwrote credentials")
	}
	if _, err := os.Stat(filepath.Join(x.guest, "host.key")); !os.IsNotExist(err) {
		t.Fatal("host key exported")
	}
	wrong, err := credentials(filepath.Join(other, "guest"), false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := x.client.Transport.(*http.Transport).TLSClientConfig
	for _, bad := range []*tls.Config{{RootCAs: cfg.RootCAs}, {RootCAs: cfg.RootCAs, Certificates: wrong.Certificates}, {RootCAs: wrong.RootCAs, Certificates: cfg.Certificates}} {
		c := http.Client{Transport: &http.Transport{TLSClientConfig: bad}, Timeout: 5 * time.Second}
		if resp, err := c.Get(x.base + "/rw/file"); err == nil {
			resp.Body.Close()
			t.Fatal("unpaired peer accepted")
		}
	}
}

func TestAccess(t *testing.T) {
	x := start(t)
	junction(t, x.rw)
	if err := os.WriteFile(filepath.Join(x.ro, "linked"), []byte("linked"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(x.ro, "linked"), filepath.Join(x.rw, "hard")); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"PUT", "MKCOL", "DELETE", "MOVE"} {
		x.check(t, method, "/读%20only/file", 403, "Destination", "/rw/dest")
		x.check(t, method, "/rw/", 403)
	}
	if x.check(t, "GET", "/读%20only/file", 200) != "original" {
		t.Fatal("RO contents changed")
	}
	for _, part := range []string{"../outside/file", "%2e%2e/file", "a%2fb", "%5c", "a:stream", "AUX.txt", "trailing.", "/file", ".reims-upload-x", "junction/file", "hard"} {
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			x.check(t, method, "/rw/"+part, 403)
		}
	}
	listing := x.check(t, "PROPFIND", "/rw/", 207, "Depth", "1")
	if strings.Contains(listing, "junction") || strings.Contains(listing, "hard") {
		t.Fatal(listing)
	}
	x.check(t, "GET", "/unknown/file", 404)
	x.check(t, "MKCOL", "/rw/子目录/", 201)
	path := "/rw/子目录/🎈.bin"
	x.check(t, "PUT", path, 201)
	x.check(t, "PUT", path, 412, "If-None-Match", "*")
	x.check(t, "PUT", path, 204)
	if x.check(t, "GET", path, 206, "Range", "bytes=1-3") != "ayl" {
		t.Fatal("range")
	}
	for _, dst := range []string{"/读%20only/file", "/rw/junction/file", "/rw/%2e%2e/file", "https://other/rw/name"} {
		x.check(t, "MOVE", path, 403, "Destination", dst)
	}
	x.check(t, "DELETE", "/rw/子目录", 409)
	x.check(t, "MOVE", path, 201, "Destination", x.base+"/rw/moved")
	x.check(t, "DELETE", "/rw/子目录", 204)
	x.check(t, "DELETE", "/rw/moved", 204)
}

// Stop a real PUT after staging begins. The parent must stay pinned through
// commit. Once released, replacing it by a junction must not redirect a new PUT.
func TestUploadPinsParent(t *testing.T) {
	x := start(t)
	junction(t, x.rw)
	x.check(t, "MKCOL", "/rw/parent", 201)
	parent := filepath.Join(x.rw, "parent")
	reader, writer := io.Pipe()
	defer writer.CloseWithError(io.ErrClosedPipe)
	done := make(chan error, 1)
	c := x.guestClient(t)
	go func() { done <- c.Put(t.Context(), "rw/parent/file", reader, 2, true) }()
	if _, err := writer.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		files, err := os.ReadDir(parent)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 1 && strings.HasPrefix(files[0].Name(), staging) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upload did not reach staging")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Rename(parent, parent+"-moved"); err == nil {
		t.Fatal("upload parent was movable during transfer")
	}
	if _, err := writer.Write([]byte("b")); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := x.check(t, "GET", "/rw/parent/file", 200); got != "ab" {
		t.Fatal(got)
	}
	if err := os.Rename(parent, parent+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(x.rw, "junction"), parent); err != nil {
		t.Fatal(err)
	}
	x.check(t, "PUT", "/rw/parent/file", 403)
	if data, err := os.ReadFile(filepath.Join(x.ro, "file")); err != nil || string(data) != "original" {
		t.Fatal("outside file changed", err)
	}
}
