package guesttools

import (
	"context"
	"errors"
	"testing"
)

func TestClipboardDirections(t *testing.T) {
	for _, d := range []Direction{Bidirectional, HostToGuest, GuestToHost} {
		t.Run(string(d), func(t *testing.T) {
			h, g := "existing host", "existing guest"
			writes := 0
			clip := func(p *string) Clipboard {
				return Clipboard{
					Read:  func(context.Context) (string, error) { return *p, nil },
					Write: func(_ context.Context, v string) error { *p = v; writes++; return nil },
				}
			}
			local, remote := clip(&h), clip(&g)
			agent := Agent{Clipboard: &remote}
			state := Sync{Direction: d}
			step := func() {
				t.Helper()
				err := state.Step(t.Context(), local, func(q Request) (Reply, error) {
					if d == GuestToHost && (q.Op == "write" || len(q.Text) > 0 || q.Expected != "") {
						t.Fatal("unexpected host payload")
					}
					if d == HostToGuest && q.Op == "read" {
						t.Fatal("requested guest text")
					}
					q.V = Protocol
					r := agent.handle(t.Context(), q)
					if r.Error != "" {
						return r, errors.New(r.Error)
					}
					return r, nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			step()
			h, g = "host conflict", "guest conflict"
			step()
			if writes != 0 {
				t.Fatal("overwrote initial or concurrent selection")
			}
			h = "代码\n😀"
			step()
			step()
			if d == GuestToHost {
				if g != "guest conflict" || writes != 0 {
					t.Fatal("exported host text")
				}
			} else if g != h || writes != 1 {
				t.Fatal("host copy failed or echoed")
			}
			g = "日志\n🔧"
			step()
			step()
			if d == HostToGuest {
				if h != "代码\n😀" || writes != 1 {
					t.Fatal("imported guest text")
				}
				h = "next host copy"
				step()
				if g != h || writes != 2 {
					t.Fatal("ignored changes left a stale baseline")
				}
			} else if h != g || (d == GuestToHost && writes != 1) || (d == Bidirectional && writes != 2) {
				t.Fatal("guest copy failed or echoed")
			}
		})
	}
}

func TestDirectionSurvivesUncertainWrite(t *testing.T) {
	s := Sync{Direction: GuestToHost}
	h, g := "old", "initial"
	uncertain := errors.New("unknown commit")
	local := Clipboard{Read: func(context.Context) (string, error) { return h, nil }, WriteIfUnchanged: func(context.Context, string, string) error { return uncertain }}
	step := func() error {
		return s.Step(t.Context(), local, func(q Request) (Reply, error) {
			if q.Op == "write" {
				t.Fatal("host text exported after failed write")
			}
			return Reply{Present: true, Digest: digest([]byte(g)), Text: []byte(g)}, nil
		})
	}
	if err := step(); err != nil {
		t.Fatal(err)
	}
	g = "new"
	if err := step(); !errors.Is(err, uncertain) {
		t.Fatal(err)
	}
	if err := step(); err != nil {
		t.Fatal("unexpected retry", err)
	}
	h = "private"
	if err := step(); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidDirectionFailsBeforeSampling(t *testing.T) {
	s := Sync{Direction: "unknown"}
	if err := s.Step(t.Context(), Clipboard{}, nil); err == nil {
		t.Fatal("invalid direction accepted")
	}
}
