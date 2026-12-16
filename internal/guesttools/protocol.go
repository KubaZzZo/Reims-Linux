// Package guesttools speaks a bounded request/reply protocol over an authenticated
// OpenSSH exec channel. Never expose Serve directly on a network listener.
package guesttools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	Version  = "0.2.1"
	Protocol = 1
	MaxText  = 256 << 10
	maxFrame = 360 << 10 // text travels as base64 so invalid UTF-8 is never repaired
)

// End the channel on lock, logout or revocation. A fresh agent re-resolves
// the desktop environment and the host discards its old selection baseline.
var ErrDesktop = errors.New("desktop session unavailable")

type System struct {
	OS                          string
	Kernel                      string
	Hostname                    string
	CPUs                        int
	CPUModel                    string
	MemoryBytes, AvailableBytes uint64
	RootBytes, RootFreeBytes    uint64
}
type Request struct {
	V        int
	Op       string
	Expected string `json:",omitempty"`
	Text     []byte `json:",omitempty"`
	Unix     int64  `json:",omitempty"`
}
type Reply struct {
	V       int
	Version string
	Error   string  `json:",omitempty"`
	Info    *System `json:",omitempty"`
	Present bool    `json:",omitempty"`
	Text    []byte  `json:",omitempty"`
	Digest  string  `json:",omitempty"`
}
type Clipboard struct {
	Read    func(context.Context) (string, error)
	Write   func(context.Context, string) error
	NoText  error
	NonText error
	// Optional local atomic replacement. Return ErrSelection for a safe retry.
	WriteIfUnchanged func(ctx context.Context, expected, text string) error
}
type Agent struct {
	Info      func() (*System, error)
	PowerOff  func(context.Context) error
	SetTime   func(context.Context, int64) error
	Clipboard *Clipboard
}

func send(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errors.New("message too large")
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(b))); err != nil {
		return err
	}
	n, err := w.Write(b)
	if n != len(b) && err == nil {
		return io.ErrShortWrite
	}
	return err
}
func receive(r io.Reader, v any) error {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return err
	}
	if n == 0 || n > maxFrame {
		return errors.New("invalid message size")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return fmt.Errorf("truncated message: %w", err)
	}
	if !utf8.Valid(b) || !json.Valid(b) {
		return errors.New("invalid message")
	}
	// Reject ambiguous JSON (including case aliases, duplicate keys and null).
	// Protocol v1 has one canonical encoding produced by send on both ends.
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	canonical, err := json.Marshal(v)
	if err != nil || !bytes.Equal(canonical, b) {
		return errors.New("non-canonical message")
	}
	return nil
}
func valid(b []byte) bool    { return len(b) <= MaxText && utf8.Valid(b) && !bytes.ContainsRune(b, 0) }
func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (c Clipboard) sample(ctx context.Context) ([]byte, string, error) {
	t, err := c.Read(ctx)
	if c.NonText != nil && errors.Is(err, c.NonText) {
		return nil, "", ErrSelection
	}
	if c.NoText != nil && errors.Is(err, c.NoText) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	b := []byte(strings.ReplaceAll(t, "\r\n", "\n"))
	if !valid(b) {
		return nil, "", errors.New("invalid clipboard text")
	}
	return b, digest(b), nil
}
func (a Agent) handle(ctx context.Context, q Request) Reply {
	r := Reply{V: Protocol, Version: Version}
	if q.V != Protocol {
		r.Error = "incompatible protocol"
		return r
	}
	if (q.Op != "write" && (q.Text != nil || q.Expected != "")) || (q.Op != "time" && q.Unix != 0) || !valid(q.Text) {
		r.Error = "invalid arguments"
		return r
	}
	var err error
	switch q.Op {
	case "ping":
	case "info":
		if a.Info == nil {
			r.Error = "info unavailable"
		} else {
			r.Info, err = a.Info()
		}
	case "poweroff":
		if a.PowerOff == nil {
			r.Error = "poweroff disabled"
		} else {
			err = a.PowerOff(ctx)
		}
	case "time":
		if a.SetTime == nil {
			r.Error = "time sync disabled"
		} else if q.Unix < 1577836800 || q.Unix >= 4102444800 {
			r.Error = "invalid time"
		} else {
			err = a.SetTime(ctx, q.Unix)
		}
	case "read", "hash", "write":
		if a.Clipboard == nil {
			r.Error = "clipboard disabled"
			break
		}
		if q.Op == "write" {
			_, current, e := a.Clipboard.sample(ctx)
			if errors.Is(e, ErrDesktop) {
				err = e
				break
			}
			if e != nil || current != q.Expected || len(q.Text) == 0 {
				r.Error = "clipboard changed or unavailable"
				break
			}
			err = a.Clipboard.Write(ctx, string(q.Text))
		} else {
			var b []byte
			b, r.Digest, err = a.Clipboard.sample(ctx)
			r.Present = r.Digest != ""
			if q.Op == "read" {
				r.Text = b
			}
		}
	default:
		r.Error = "unsupported operation"
	}
	if errors.Is(err, ErrDesktop) {
		return Reply{V: Protocol, Version: Version, Error: ErrDesktop.Error()}
	}
	if err != nil {
		return Reply{V: Protocol, Version: Version, Error: "guest operation failed or permission denied"}
	}
	return r
}

func (a Agent) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	for {
		var q Request
		if err := receive(in, &q); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		r := a.handle(ctx, q)
		if err := send(out, r); err != nil {
			return err
		}
		if q.V != Protocol {
			return errors.New("incompatible protocol")
		}
	}
}

type Client struct {
	In  io.Reader
	Out io.Writer
}

func (c Client) Call(q Request) (Reply, error) {
	q.V = Protocol
	var r Reply
	if err := send(c.Out, q); err != nil {
		return r, err
	}
	if err := receive(c.In, &r); err != nil {
		return r, err
	}
	if r.V != Protocol || r.Version == "" {
		return r, errors.New("incompatible Guest Tools")
	}
	if (q.Op == "hash" || q.Op == "read" || q.Op == "write") && (r.Error == "clipboard changed or unavailable" || r.Error == "guest operation failed or permission denied") {
		return r, ErrSelection
	}
	if r.Error != "" {
		return r, fmt.Errorf("agent: %.120q", r.Error)
	}
	if !valid(r.Text) || (q.Op == "read" && (r.Present && digest(r.Text) != r.Digest || !r.Present && len(r.Text) > 0)) {
		return r, errors.New("invalid clipboard response")
	}
	return r, nil
}
