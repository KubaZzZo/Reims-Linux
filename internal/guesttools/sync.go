package guesttools

import (
	"context"
	"errors"
)

type Direction string

const (
	Bidirectional Direction = "bidirectional"
	HostToGuest   Direction = "host-to-guest"
	GuestToHost   Direction = "guest-to-host"
)

func (d Direction) Valid() bool {
	return d == Bidirectional || d == HostToGuest || d == GuestToHost
}

// Sync keeps a per-connection baseline. A new connection never exports an
// existing selection. If both changed while we were polling, preserve both.
type Sync struct {
	Direction   Direction // Set once per connection. Zero preserves bidirectional sync.
	ready       bool
	host, guest string
}

var ErrSelection = errors.New("selection temporarily unavailable")

type Call func(Request) (Reply, error)

func (s *Sync) Step(ctx context.Context, local Clipboard, call Call) error {
	if s.Direction != "" && !s.Direction.Valid() {
		return errors.New("invalid clipboard direction")
	}
	b, h, err := local.sample(ctx)
	if err != nil {
		return ErrSelection
	}
	r, err := call(Request{Op: "hash"})
	if err != nil {
		return err
	}
	g := r.Digest
	if s.ready && h != g {
		switch {
		case s.Direction != GuestToHost && h != s.host && g == s.guest && h != "":
			// Guest checks the expected digest again immediately before writing.
			if _, err = call(Request{Op: "write", Text: b, Expected: g}); err != nil {
				return err
			}
			g = h
		case s.Direction != HostToGuest && g != s.guest && h == s.host && g != "":
			r, err = call(Request{Op: "read"})
			if err != nil {
				return err
			}
			if !r.Present || digest(r.Text) != g {
				return ErrSelection
			}
			if local.WriteIfUnchanged != nil {
				if err := local.WriteIfUnchanged(ctx, string(b), string(r.Text)); err != nil {
					if !errors.Is(err, ErrSelection) {
						s.ready = false // Resample both sides without changing direction.
					}
					return err
				}
			} else {
				_, check, err := local.sample(ctx)
				if err != nil || check != h {
					return ErrSelection
				}
				if err = local.Write(ctx, string(r.Text)); err != nil {
					return ErrSelection
				}
			}
			h = g
		}
	}
	s.ready, s.host, s.guest = true, h, g
	return nil
}
