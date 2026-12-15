package poc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func graphicsDLLFixture(t *testing.T) (Config, Options) {
	t.Helper()
	c, o := fixture(t)
	c = testedGraphicsConfig(t, c)
	c.GraphicsDLLs = GraphicsDLLs{}
	for _, name := range []string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"} {
		path := filepath.Join(filepath.Dir(c.QEMU), name)
		if err := os.WriteFile(path, []byte("synthetic "+name), 0600); err != nil {
			t.Fatal(err)
		}
		digest, err := hashFile(path)
		if err != nil {
			t.Fatal(err)
		}
		c.GraphicsDLLs[name] = strings.ToUpper(digest)
	}
	return c, o
}

func TestGraphicsDLLsConfigValidation(t *testing.T) {
	for _, kind := range []string{"valid", "legacy", "empty-group", "missing-key", "extra-key", "redirect-key", "empty-hash", "malformed-hash", "wrong-hash", "missing-file", "empty-file", "directory", "profile", "version"} {
		t.Run(kind, func(t *testing.T) {
			c, _ := graphicsDLLFixture(t)
			path := filepath.Join(filepath.Dir(c.QEMU), "libvirglrenderer-1.dll")
			switch kind {
			case "legacy":
				c.GraphicsDLLs = nil
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "empty-group":
				c.GraphicsDLLs = GraphicsDLLs{}
			case "missing-key":
				delete(c.GraphicsDLLs, "SDL2.dll")
			case "extra-key":
				c.GraphicsDLLs["unexpected.dll"] = strings.Repeat("0", 64)
			case "redirect-key":
				c.GraphicsDLLs["../SDL2.dll"] = c.GraphicsDLLs["SDL2.dll"]
				delete(c.GraphicsDLLs, "SDL2.dll")
			case "empty-hash":
				c.GraphicsDLLs["SDL2.dll"] = ""
			case "malformed-hash":
				c.GraphicsDLLs["SDL2.dll"] = strings.Repeat("z", 64)
			case "wrong-hash":
				c.GraphicsDLLs["SDL2.dll"] = strings.Repeat("0", 64)
			case "missing-file", "directory":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if kind == "directory" {
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				}
			case "empty-file":
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "profile":
				c.Profile, c.CPU, c.IRQChip = "qemu-virgl-whpx-v0.0.5", "qemu64", "off"
			case "version":
				c.Version = "11.0.1"
			}
			err := c.Validate()
			if kind == "valid" || kind == "legacy" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "graphicsDLLs") {
				t.Fatalf("invalid DLL group accepted or unrelated failure: %v", err)
			}
		})
	}
}

func TestGraphicsDLLsRejectSymlink(t *testing.T) {
	c, _ := graphicsDLLFixture(t)
	path := filepath.Join(filepath.Dir(c.QEMU), "SDL2.dll")
	target := path + ".original"
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink creation unavailable without additional privilege: %v", err)
	}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "redirection") {
		t.Fatalf("redirected DLL accepted: %v", err)
	}
}

func TestGraphicsDLLsLoadConfigAndLockedLaunch(t *testing.T) {
	c, o := graphicsDLLFixture(t)
	path := filepath.Join(filepath.Dir(c.QEMU), "runtime.json")
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"} {
		dll := filepath.Join(filepath.Dir(c.QEMU), name)
		original, err := os.ReadFile(dll)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dll, append(original, '!'), 0600); err != nil {
			t.Fatal(err)
		}
		r := &fakeRunner{version: "11.0.0"}
		var out bytes.Buffer
		log, err := Launch(context.Background(), loaded, o, r, &out)
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "SHA-256") || log == "" {
			t.Fatalf("locked launch failed to reject DLL drift: %s %v", log, err)
		}
		if len(r.calls) != 0 {
			t.Fatal("runner called before DLL validation")
		}
		if err := os.WriteFile(dll, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"null", `{}`, `{"SDL2.dll":{"path":"elsewhere","sha256":"ignored"}}`, `{"unknown.dll":"digest"}`} {
		if err := os.WriteFile(path, []byte(`{"graphicsDLLs":`+value+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		bad, err := LoadConfig(path)
		if err == nil {
			err = bad.validateGraphicsDLLs()
		}
		if err == nil {
			t.Fatalf("invalid JSON group accepted: %s", value)
		}
	}
}
