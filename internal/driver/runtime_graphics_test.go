package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reims-linux/internal/poc"
)

func TestGraphicsDLLsDriverValidationAndStartRecheck(t *testing.T) {
	d, h, req := graphicsFixture(t, func(c *poc.Config) {
		c.GraphicsDLLs = poc.GraphicsDLLs{}
		for _, name := range []string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"} {
			b := []byte("synthetic " + name)
			if err := os.WriteFile(filepath.Join(filepath.Dir(c.QEMU), name), b, 0600); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(b)
			c.GraphicsDLLs[name] = hex.EncodeToString(sum[:])
		}
	})
	ctx := context.Background()
	if issues := d.ValidateCreate(ctx, req); len(issues) != 0 {
		t.Fatal(issues)
	}
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	set := SetRequest{Name: req.Name, Changes: map[string]any{"cpus": 3}}
	if issues := d.ValidateSet(ctx, set); len(issues) != 0 {
		t.Fatal(issues)
	}
	c, err := poc.LoadConfig(req.Options["runtime_config"].(string))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libvirglrenderer-1.dll", "libepoxy-0.dll", "SDL2.dll"} {
		path := filepath.Join(filepath.Dir(c.QEMU), name)
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(original, '!'), 0600); err != nil {
			t.Fatal(err)
		}
		peer := req
		peer.Name = "peer"
		if issues := d.ValidateCreate(ctx, peer); len(issues) == 0 || !strings.Contains(issues[0].Message, name) {
			t.Fatalf("ValidateCreate accepted drift: %+v", issues)
		}
		if issues := d.ValidateSet(ctx, set); len(issues) == 0 || !strings.Contains(issues[0].Message, name) {
			t.Fatalf("ValidateSet accepted drift: %+v", issues)
		}
		if err := d.Start(ctx, req.Name); err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("Start accepted drift: %v", err)
		}
		if h.spawns != 0 {
			t.Fatal("driver spawned changed runtime")
		}
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatalf("restored pinned DLLs rejected: %v", err)
	}
	if h.spawns != 1 {
		t.Fatalf("unexpected synthetic spawn count: %d", h.spawns)
	}
	if err := d.Stop(ctx, req.Name, false); err != nil {
		t.Fatal(err)
	}
}
