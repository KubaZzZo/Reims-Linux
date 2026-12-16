package main

import "testing"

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
