package driver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPresentationSettingsDefaultsValidationAndLaunchAgree(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Settings.DisplayWidth != 1920 || r.Settings.DisplayHeight != 1080 || r.Settings.SDLScaling != "linear" || r.Settings.GraphicsRecovery != "manual" {
		t.Fatalf("new defaults %+v %v", r.Settings, err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(h.args, " "), "virtio-vga-gl,xres=1920,yres=1080") || !slices.Equal(h.env, []string{"SDL_RENDER_SCALE_QUALITY=linear"}) {
		t.Fatalf("presentation not applied: %v %v", h.args, h.env)
	}
	if err := d.Stop(ctx, req.Name, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]any{
		{"display_width": 0}, {"display_height": 0}, {"display_width": 639}, {"display_height": 479}, {"display_width": 3841}, {"display_height": 2161},
		{"display_width": 1920.5}, {"sdl_scaling": "best"}, {"sdl_scaling": "linear\nOTHER=1"}, {"graphics_recovery": "force"},
	} {
		req := SetRequest{Name: req.Name, Changes: bad}
		if issues := d.ValidateSet(ctx, req); len(issues) == 0 {
			t.Fatalf("invalid presentation validation accepted %+v", bad)
		}
		if err := d.Set(ctx, req); err == nil {
			t.Fatalf("invalid presentation Set accepted %+v", bad)
		}
	}
	for _, good := range []map[string]any{
		{"display_width": 1280, "display_height": 720, "sdl_scaling": "nearest"},
		{"display_width": 0, "display_height": 0, "sdl_scaling": ""},
		{"display_width": 3840, "display_height": 2160, "display": "none", "sdl_scaling": "linear"},
	} {
		update := SetRequest{Name: req.Name, Changes: good}
		if issues := d.ValidateSet(ctx, update); len(issues) != 0 {
			t.Fatal(issues)
		}
		if err := d.Set(ctx, update); err != nil {
			t.Fatal(err)
		}
		if err := d.Start(ctx, req.Name); err != nil {
			t.Fatal(err)
		}
		args := strings.Join(h.args, " ")
		switch good["display_width"] {
		case 1280:
			if !strings.Contains(args, ",xres=1280,yres=720") || !slices.Equal(h.env, []string{"SDL_RENDER_SCALE_QUALITY=nearest"}) {
				t.Fatalf("custom settings lost %s %v", args, h.env)
			}
		case 0:
			if strings.Contains(args, ",xres=") || len(h.env) != 0 {
				t.Fatalf("zero legacy settings changed flags %s %v", args, h.env)
			}
		case 3840:
			if !strings.Contains(args, "-display none") || len(h.env) != 0 {
				t.Fatalf("headless SDL hint applied %s %v", args, h.env)
			}
		}
		if err := d.Stop(ctx, req.Name, true); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOldRegistryWithoutPresentationFieldsPreservesLaunch(t *testing.T) {
	d, h, req := graphicsFixture(t, nil)
	req.Options["gpu"] = "virgl"
	ctx := context.Background()
	if _, err := d.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d.root, req.Name, "driver.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	s := raw["settings"].(map[string]any)
	for _, key := range []string{"display_width", "display_height", "sdl_scaling", "graphics_recovery"} {
		delete(s, key)
	}
	delete(raw, "graphics")
	b, _ = json.Marshal(raw)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, req.Name); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(h.args, " ")
	if strings.Contains(args, ",xres=") || len(h.env) != 0 || !strings.Contains(args, "virtio-vga-gl -display sdl,gl=on") {
		t.Fatalf("legacy presentation changed %s %v", args, h.env)
	}
	r, err := d.load(req.Name)
	if err != nil || r.Settings.GPU != "virgl" || r.Settings.DisplayWidth != 0 || r.Settings.SDLScaling != "" {
		t.Fatalf("legacy record migrated %+v %v", r, err)
	}
}
