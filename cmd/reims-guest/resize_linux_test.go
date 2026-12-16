package main

import "testing"

func TestHotplugWithoutActiveMarker(t *testing.T) {
	const query = `Virtual-1 connected primary 1280x800+0+0
   1232x752     164.99 +
   1280x768      59.87
  1280x800 (0x41) 236.070MHz -HSync -VSync
`
	_, mode, current, err := chooseMode(query, 1232, 752)
	if err != nil || current != "1280x800" || mode != "1232x752" {
		t.Fatal(mode, current, err)
	}
	_, mode, _, err = chooseMode(query, 1280, 800)
	if err != nil || mode != "1280x768" {
		t.Fatal(mode, err)
	}
}

func TestChooseMode(t *testing.T) {
	const screen = `Screen 0: minimum 320 x 200, current 1280 x 800, maximum 8192 x 8192
Virtual-1 connected primary 1280x800+0+0
   1280x800     164.99*+
   5120x2160     50.00
   1920x1080     60.00
   800x600       60.00
   1281x771_custom 60.00
Virtual-2 disconnected
   1281x771      60.00
`
	for _, tc := range []struct {
		w, h int
		want string
	}{{1281, 771, "1280x800"}, {640, 480, "800x600"}, {3840, 2160, "1920x1080"}} {
		output, mode, current, err := chooseMode(screen, tc.w, tc.h)
		if err != nil || output != "Virtual-1" || mode != tc.want || current != "1280x800" {
			t.Fatal(output, mode, current, err)
		}
	}
	for _, bad := range []string{"", screen + "Virtual-3 connected", "X connected\n   800x600 60", "--unsafe connected\n  800x600 60*"} {
		if _, _, _, err := chooseMode(bad, 800, 600); err == nil {
			t.Fatal("invalid output accepted")
		}
	}
}
