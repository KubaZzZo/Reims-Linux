//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"reims-linux/internal/guesttools"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Run in a dedicated test process. A private window station owns a separate
// clipboard. Never fall back to the user's interactive station.
func TestIsolatedRoundTrip(t *testing.T) {
	if os.Getenv("REIMS_ISOLATED_LAB") != "yes" {
		t.Skip("requires a disposable guest with a dedicated desktop")
	}
	local := localClipboard()
	if os.Getenv("REIMS_HOST_SOURCE") == "memory" {
		local = guesttools.Clipboard{}
		var memory string
		local.Read = func(context.Context) (string, error) { return memory, nil }
		local.Write = func(_ context.Context, s string) error { memory = s; return nil }
		local.WriteIfUnchanged = func(_ context.Context, expected, s string) error {
			if memory != expected {
				return guesttools.ErrSelection
			}
			memory = s
			return nil
		}
		t.Log("host fixture: memory")
	} else {
		user32 := syscall.NewLazyDLL("user32.dll")
		get := user32.NewProc("GetProcessWindowStation")
		old, _, _ := get.Call()
		name := syscall.StringToUTF16Ptr("ReimsTest" + strconv.Itoa(os.Getpid()))
		station, _, err := user32.NewProc("CreateWindowStationW").Call(uintptr(unsafe.Pointer(name)), 0, 0x000B, 0)
		if station == 0 || station == old {
			t.Fatal("create station", err)
		}
		defer user32.NewProc("CloseWindowStation").Call(station)
		set := user32.NewProc("SetProcessWindowStation")
		if ok, _, err := set.Call(station); ok == 0 {
			t.Fatal("isolate", err)
		}
		defer set.Call(old)
		if actual, _, _ := get.Call(); actual != station {
			t.Fatal("wrong window station")
		}
	}
	port, _ := strconv.Atoi(os.Getenv("REIMS_PORT"))
	args, e := (endpoint{port, os.Getenv("REIMS_USER"), os.Getenv("REIMS_KEY"), os.Getenv("REIMS_PIN")}).args()
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	env := `DISPLAY=:87 XAUTHORITY="$HOME/reims-lab/Xauthority" WAYLAND_DISPLAY=`
	read := `"$HOME/.local/bin/xclip" -selection clipboard -out -target UTF8_STRING`
	write := `"$HOME/.local/bin/xclip" -selection clipboard -in -silent -target UTF8_STRING`
	display := os.Getenv("REIMS_DISPLAY")
	if display == "wayland" || display == "login-wayland" {
		env = `WAYLAND_DISPLAY=wayland-1 DISPLAY=`
		read = `"$HOME/.local/bin/wl-paste" --no-newline --type "text/plain;charset=utf-8"`
		write = `"$HOME/.local/bin/wl-copy" --type "text/plain;charset=utf-8"`
	}
	entry := env + ` REIMS_TEST_DISPLAY=isolated "$HOME/reims-lab/guest.test"`
	if display == "login-wayland" {
		// The installed agent discovers and checks the active session itself.
		// Only the external reader and writer need an explicit display.
		env = `WAYLAND_DISPLAY="$(systemctl --user show-environment | sed -n 's/^WAYLAND_DISPLAY=//p')" DISPLAY=`
		entry = desktop
	}
	command := func(s string) *exec.Cmd { return exec.CommandContext(ctx, "ssh", append(args, env+" "+s)...) }
	cmd := exec.CommandContext(ctx, "ssh", append(args, entry)...)
	in, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		in.Close()
		out.Close()
		cancel()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	client := guesttools.Client{In: out, Out: in}
	var sync guesttools.Sync
	count := 0
	step := func() {
		t.Helper()
		if err := sync.Step(ctx, local, func(q guesttools.Request) (guesttools.Reply, error) {
			if q.Op == "write" {
				count++
			}
			return client.Call(q)
		}); err != nil {
			t.Fatal(err)
		}
	}
	step()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	sample := "宿主😀\n第二行\n" + suffix + "\n"
	if e = local.Write(ctx, sample); e != nil {
		t.Fatal(e)
	}
	step()
	step()
	got, e := command(read).Output()
	if e != nil || string(got) != sample {
		t.Fatal("guest mismatch", len(got), e)
	}
	reverse := "来宾\n返回 🐈\n" + suffix + "\n"
	writer := command(write + " >/dev/null 2>&1")
	writer.Stdin = strings.NewReader(reverse)
	if e = writer.Run(); e != nil {
		t.Fatal(e)
	}
	step()
	step()
	text, e := local.Read(ctx)
	if e != nil || text != reverse || count != 1 {
		t.Fatal("host mismatch or loop", len(text), count, e)
	}
	// Verify both one-way policies on the same real transport before closing
	// it. A fresh baseline must not replay either side's previous selection.
	for _, direction := range []guesttools.Direction{guesttools.HostToGuest, guesttools.GuestToHost} {
		sync = guesttools.Sync{Direction: direction}
		step()
		before := count
		hostCopy := string(direction) + " 宿主 " + suffix
		guestCopy := string(direction) + " 来宾 " + suffix
		if err := local.Write(ctx, hostCopy); err != nil {
			t.Fatal(err)
		}
		step()
		wantGuest := reverse
		if direction == guesttools.HostToGuest {
			wantGuest = hostCopy
			before++
		}
		if got, err := command(read).Output(); err != nil || string(got) != wantGuest || count != before {
			t.Fatalf("%s: guest match=%t, previous=%t, writes=%d want=%d, read error=%v",
				direction, string(got) == wantGuest, string(got) == reverse, count, before, err)
		}
		writer := command(write + " >/dev/null 2>&1")
		writer.Stdin = strings.NewReader(guestCopy)
		if err := writer.Run(); err != nil {
			t.Fatal(err)
		}
		step()
		step()
		wantHost := hostCopy
		if direction == guesttools.GuestToHost {
			wantHost = guestCopy
		}
		if got, err := local.Read(ctx); err != nil || got != wantHost || count != before {
			t.Fatal(direction, "unexpected host selection or loop", err)
		}
		reverse = guestCopy
		t.Log(direction, "passed")
	}
	sync = guesttools.Sync{}
	step()
	last := "断线保留\n" + suffix
	if e = local.Write(ctx, last); e != nil {
		t.Fatal(e)
	}
	step()
	in.Close()
	if e = cmd.Wait(); e != nil {
		t.Fatal(e)
	}
	time.Sleep(500 * time.Millisecond)
	got, e = command(read).Output()
	if e != nil || string(got) != last {
		t.Fatal("selection lost after disconnect", e)
	}
}
