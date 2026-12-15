package guesttools

import (
	"context"
	"errors"
)

// Sync keeps a per-connection baseline. A new connection never exports an
// existing selection. If both changed while we were polling, preserve both.
type Sync struct {
	ready       bool
	host, guest string
}

type Call func(Request) (Reply, error)

func (s *Sync) Step(ctx context.Context, local Clipboard, call Call) error {
	b, h, err := local.sample(ctx)
	if err != nil {
		return err
	}
	r, err := call(Request{Op: "hash"})
	if err != nil {
		return err
	}
	g := r.Digest
	if s.ready && h != g {
		switch {
		case h != s.host && g == s.guest && h != "":
			// Guest checks the expected digest again immediately before writing.
			if _, err = call(Request{Op: "write", Text: b, Expected: g}); err != nil {
				return err
			}
			g = h
		case g != s.guest && h == s.host && g != "":
			r, err = call(Request{Op: "read"})
			if err != nil {
				return err
			}
			if !r.Present || digest(r.Text) != g {
				return errors.New("guest selection changed during transfer")
			}
			_, check, err := local.sample(ctx)
			if err != nil {
				return err
			}
			if check != h {
				return errors.New("host selection changed during transfer")
			}
			if err = local.Write(ctx, string(r.Text)); err != nil {
				return err
			}
			h = g
		}
	}
	s.ready, s.host, s.guest = true, h, g
	return nil
}
