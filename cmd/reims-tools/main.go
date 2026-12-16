// reims-tools connects only to an explicitly pinned loopback SSH forward.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"reims-linux/internal/driver"
	"reims-linux/internal/guesttools"
)

const agent = `exec "$HOME/.local/lib/reims-guest/agent"`
const desktop = `exec "$HOME/.local/lib/reims-guest/agent" session`

func session(parent context.Context, args []string, op string, direction guesttools.Direction) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	remote := agent
	if op == "clipboard" {
		remote = desktop
	}
	cmd := exec.CommandContext(ctx, "ssh", append(args, remote)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { in.Close(); out.Close(); cancel(); cmd.Wait() }()
	client := guesttools.Client{In: out, Out: in}
	call := func(q guesttools.Request) (guesttools.Reply, error) {
		timeout := time.AfterFunc(12*time.Second, cancel)
		defer timeout.Stop()
		return client.Call(q)
	}
	state := guesttools.Sync{Direction: direction}
	local := localClipboard()
	paused := false
	for first := true; ; first = false {
		// Paused host selections can suppress all other RPCs.
		if first || op == "watch" || paused {
			r, err := call(guesttools.Request{Op: "ping"})
			if err != nil {
				return fmt.Errorf("guest unavailable (check pinned SSH, installation and session): %w", err)
			}
			if first {
				fmt.Fprintf(os.Stderr, "connected guest=%q protocol=%d\n", r.Version, r.V)
			}
			if op == "detect" || op == "ensure" {
				if r.Version != guesttools.Version {
					fmt.Println("version-mismatch")
					if op == "ensure" {
						return errors.New("use install explicitly to replace a different version")
					}
				} else {
					fmt.Println("ready")
				}
				return nil
			}
			if op == "status" {
				return nil
			}
		}
		delay := 3 * time.Second
		switch op {
		case "clipboard":
			if err := state.Step(ctx, local, call); err != nil {
				if !errors.Is(err, guesttools.ErrSelection) {
					return err
				}
				if !paused {
					fmt.Fprintln(os.Stderr, "clipboard paused, will retry")
				}
				paused = true
			} else {
				if first || paused {
					fmt.Fprintf(os.Stderr, "synchronizing new text selections (%s)\n", direction)
				}
				paused = false
				delay = 400 * time.Millisecond
			}
		case "watch":
			fmt.Println("heartbeat")
		case "info", "poweroff", "time":
			q := guesttools.Request{Op: op}
			if op == "time" {
				q.Unix = time.Now().Unix()
			}
			r, err := call(q)
			if err != nil {
				return err
			}
			if op == "info" {
				if r.Info == nil {
					return errors.New("missing guest information")
				}
				return json.NewEncoder(os.Stdout).Encode(r.Info)
			}
			return nil
		default:
			return errors.New("unknown operation")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}
func run(ctx context.Context) error {
	var e endpoint
	vmDir := flag.String("vm-dir", "", "absolute running L3 VM directory (instead of -port)")
	flag.IntVar(&e.port, "port", 0, "VM's loopback SSH forward")
	flag.StringVar(&e.user, "user", "", "guest account")
	flag.StringVar(&e.identity, "identity", "", "absolute path to SSH key")
	flag.StringVar(&e.known, "known-hosts", "", "absolute path to verified known_hosts")
	file := flag.String("guest", "reims-guest", "Linux binary for install")
	source := flag.String("file", "", "regular file for send")
	var direction guesttools.Direction
	flag.Func("direction", "clipboard only: bidirectional (default), host-to-guest or guest-to-host", func(value string) error {
		if direction != "" || !guesttools.Direction(value).Valid() {
			return errors.New("specify one of bidirectional, host-to-guest or guest-to-host exactly once")
		}
		direction = guesttools.Direction(value)
		return nil
	})
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "reims-tools [flags] detect|ensure|install|rollback|uninstall|status|info|watch|clipboard|follow|send|poweroff|time|version")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		return errors.New("one operation required")
	}
	op := flag.Arg(0)
	if direction != "" && op != "clipboard" {
		return errors.New("-direction applies only to clipboard")
	}
	if direction == "" {
		direction = guesttools.Bidirectional
	}
	if op == "version" {
		fmt.Println(guesttools.Version)
		return nil
	}
	var target driver.DisplayTarget
	if *vmDir != "" {
		if e.port != 0 {
			return errors.New("use either -vm-dir or -port")
		}
		var err error
		e.port, target, err = driver.GuestConnection(*vmDir)
		if err != nil {
			return err
		}
	}
	args, err := e.args()
	if err != nil {
		return err
	}
	switch op {
	case "send":
		return send(ctx, args, *source)
	case "follow":
		return follow(ctx, target, args)
	case "detect", "ensure":
		present, err := installed(ctx, args)
		if err != nil {
			return err
		}
		if !present {
			if op == "detect" {
				fmt.Println("absent")
				return nil
			}
			if err = manage(ctx, args, "ensure", *file, guesttools.Version); err != nil {
				return err
			}
		}
		return session(ctx, args, op, direction)
	case "install", "rollback", "uninstall":
		return manage(ctx, args, op, *file, guesttools.Version)
	case "status", "info", "time", "poweroff":
		return session(ctx, args, op, direction)
	case "watch", "clipboard":
		for ctx.Err() == nil {
			err := session(ctx, args, op, direction)
			if ctx.Err() != nil {
				return nil
			}
			fmt.Fprintf(os.Stderr, "disconnected: %v, retrying in 3s\n", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
			}
		}
		return nil
	default:
		flag.Usage()
		return errors.New("unknown operation")
	}
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	guesttools.CancelOnManagerExit(cancel)
	err := run(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
