package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestKScreenCommand(t *testing.T) {
	t.Setenv("KSCREEN_BACKEND_INPROCESS", "1")
	t.Setenv("QT_QPA_PLATFORM", "xcb")
	t.Setenv("WAYLAND_DISPLAY", "wayland-1")
	for _, arg := range []string{"-j", "output.63.mode.77"} {
		cmd := kscreenCommand(t.Context(), arg)
		if !slices.Equal(cmd.Args, []string{"/usr/bin/kscreen-doctor", arg}) {
			t.Fatal(cmd.Args)
		}
		env := cmd.Environ()
		for _, want := range []string{"KSCREEN_BACKEND_INPROCESS=0", "QT_QPA_PLATFORM=wayland", "WAYLAND_DISPLAY=wayland-1", "LC_ALL=C"} {
			if !slices.Contains(env, want) {
				t.Errorf("%s missing %s", arg, want)
			}
		}
	}
	if os.Getenv("KSCREEN_BACKEND_INPROCESS") != "1" || os.Getenv("QT_QPA_PLATFORM") != "xcb" {
		t.Fatal("KScreen settings leaked into the agent environment")
	}
}

func TestKScreen(t *testing.T) {
	const output = `{"connected":true,"enabled":true,"id":63,"rotation":1,"currentModeId":"65","modes":[{"id":"65","size":{"width":1280,"height":768}},{"id":"77","size":{"width":1280,"height":800}}]}`
	parse := func(text string) (selection, error) {
		return chooseKScreen([]byte(`{"outputs":[`+text+`]}`), 1280, 800)
	}
	s, err := parse(output)
	if err != nil || s != (selection{"63", "1280x800", "1280x768", "77"}) {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"", output + "," + output, strings.Replace(output, "77", "a.disable", 1), strings.Replace(output, "65", "0", 1), strings.Replace(output, "rotation\":1", "rotation\":2", 1)} {
		if _, err := parse(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
