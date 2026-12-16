package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"reims-linux/internal/clipboard"
	"reims-linux/internal/guesttools"
)

func TestLocalConditionalSync(t *testing.T) {
	if localClipboard().WriteIfUnchanged == nil {
		t.Fatal("missing Windows conditional writer")
	}
	for _, fail := range []error{clipboard.ErrChanged, clipboard.ErrClear, clipboard.ErrAfterClear, clipboard.ErrCommitUnknown} {
		t.Run(fail.Error(), func(t *testing.T) {
			host, guest := "old", "initial"
			writes := 0
			local := guesttools.Clipboard{
				Read: func(context.Context) (string, error) { return host, nil },
				WriteIfUnchanged: func(_ context.Context, expected, text string) error {
					writes++
					if expected != "old" || text != "new" {
						t.Fatal("wrong compare or replacement")
					}
					if writes == 1 {
						switch fail {
						case clipboard.ErrChanged:
							host = "concurrent copy"
						case clipboard.ErrAfterClear:
							host = ""
						}
						return localWriteError(fail)
					}
					host = text
					return nil
				},
			}
			remote := guesttools.Clipboard{Read: func(context.Context) (string, error) { return guest, nil }}
			var state guesttools.Sync
			// Use the real codec with an in-memory agent.
			step := func() error {
				return state.Step(t.Context(), local, func(q guesttools.Request) (guesttools.Reply, error) {
					if q.Op != "hash" && q.Op != "read" {
						t.Fatalf("unexpected %s", q.Op)
					}
					var in, out bytes.Buffer
					agent := guesttools.Agent{Clipboard: &remote}
					client := guesttools.Client{Out: &in, In: &out}
					client.In = readerFunc(func(b []byte) (int, error) {
						if in.Len() > 0 {
							if err := agent.Serve(t.Context(), &in, &out); err != nil {
								return 0, err
							}
						}
						return out.Read(b)
					})
					return client.Call(q)
				})
			}
			if err := step(); err != nil {
				t.Fatal(err)
			}
			guest = "new"
			err := step()
			retry := fail == clipboard.ErrChanged || fail == clipboard.ErrClear
			if !errors.Is(err, fail) || errors.Is(err, guesttools.ErrSelection) != retry {
				t.Fatal(err)
			}
			if err := step(); err != nil {
				t.Fatal(err)
			}
			if fail == clipboard.ErrClear {
				if writes != 2 || host != "new" {
					t.Fatal("did not retry safe failure")
				}
			} else if writes != 1 {
				t.Fatal("unexpected replay")
			}
		})
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
