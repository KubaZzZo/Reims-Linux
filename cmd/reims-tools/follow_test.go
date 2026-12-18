package main

import (
	"testing"

	"reims-linux/internal/driver"
)

func TestFollowTransitions(t *testing.T) {
	base := driver.DisplaySample{Window: 1, Monitor: 1, DPI: 120, Width: 1280, Height: 800}
	for _, test := range []struct {
		name   string
		change func(*driver.DisplaySample)
	}{
		{"monitor", func(s *driver.DisplaySample) { s.Monitor++ }},
		{"dpi", func(s *driver.DisplaySample) { s.DPI = 144 }},
		{"window", func(s *driver.DisplaySample) { s.Window++ }},
	} {
		t.Run(test.name, func(t *testing.T) {
			var state followState
			other := base
			test.change(&other)
			if _, ok := state.observe(base); ok {
				t.Fatal("first sample triggered resize")
			}
			if _, ok := state.observe(other); ok {
				t.Fatal("mixed samples triggered resize")
			}
			if got, ok := state.observe(other); !ok || got != (size{1280, 800}) {
				t.Fatal(got, ok)
			}
		})
	}
}

func TestFollowPhysicalBoundsAndRestore(t *testing.T) {
	var f followState
	s := driver.DisplaySample{Window: 1, Monitor: 2, DPI: 144, Width: 4096, Height: 2400}
	check := func(sample driver.DisplaySample, want size, ready bool) {
		t.Helper()
		if got, ok := f.observe(sample); ok != ready || got != want {
			t.Fatalf("sample %+v gave %v, %t, wanted %v, %t", sample, got, ok, want, ready)
		}
	}
	maxSize := size{3840, 2160}
	check(s, maxSize, false)
	s.Width = 4200
	check(s, maxSize, false)
	check(s, maxSize, true)
	f.applied = maxSize
	s.Monitor++
	check(s, maxSize, false)
	check(s, maxSize, false)
	s.Width, s.Height = 600, 400
	minSize := size{640, 480}
	check(s, minSize, false)
	check(driver.DisplaySample{}, size{}, false)
	check(s, minSize, false)
	check(s, minSize, true)
}

func TestFollowMoveThenResize(t *testing.T) {
	s := driver.DisplaySample{Window: 1, Monitor: 1, DPI: 96, Width: 1280, Height: 800}
	f := followState{prior: s, applied: size{1280, 800}}
	s.Monitor, s.DPI = 2, 144
	if _, ready := f.observe(s); ready {
		t.Fatal("move repeated the applied size")
	}
	s.Width, s.Height = 1920, 1200
	if _, ready := f.observe(s); ready {
		t.Fatal("first resized sample triggered resize")
	}
	if got, ready := f.observe(s); !ready || got != (size{1920, 1200}) {
		t.Fatalf("stable physical size gave %v, ready %t", got, ready)
	}
}

func TestFollowConfirmation(t *testing.T) {
	for _, v := range []string{"", "ready", "800x600 extra", "99999x800", "800x0", "800x600x60"} {
		if validMode(v) {
			t.Fatal("unconfirmed mode", v)
		}
	}
	for _, v := range []string{"640x480", "1280x768", "3840x2160"} {
		if !validMode(v) {
			t.Fatal(v)
		}
	}
}
