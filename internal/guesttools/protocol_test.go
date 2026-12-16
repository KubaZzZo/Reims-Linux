package guesttools

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestProtocol(t *testing.T) {
	var in, out bytes.Buffer
	for _, q := range []Request{{V: 1, Op: "ping"}, {V: 1, Op: "poweroff"}, {V: 1, Op: "time"}, {V: 1, Op: "read"}, {V: 1, Op: "exec"}, {V: 2, Op: "ping"}} {
		if err := send(&in, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Agent{}).Serve(t.Context(), &in, &out); err == nil {
		t.Fatal("future version accepted")
	}
	for i := range 6 {
		var r Reply
		if err := receive(&out, &r); err != nil || r.V != 1 || r.Version != Version || (i == 0) != (r.Error == "") {
			t.Fatal(i, r, err)
		}
	}
}
func TestBoundaries(t *testing.T) {
	for _, b := range [][]byte{nil, {0, 0, 0, 0}, {0xff, 0xff, 0xff, 0xff}, {0, 0, 0, 3, 1}, {0, 0, 0, 1, 0xff}} {
		if receive(bytes.NewReader(b), &Request{}) == nil {
			t.Fatal("accepted invalid frame")
		}
	}
	for _, b := range []string{`{"Op":"ping","unknown":1}`, `{} {}`, `{"Op":"ping","Op":"poweroff"}`, `null`} {
		var buf bytes.Buffer
		binary.Write(&buf, binary.BigEndian, uint32(len(b)))
		buf.WriteString(b)
		if receive(&buf, &Request{}) == nil {
			t.Fatalf("accepted %s", b)
		}
	}
	for _, b := range [][]byte{{0}, {0xff}, bytes.Repeat([]byte{'a'}, MaxText+1)} {
		if valid(b) {
			t.Fatal("accepted invalid text")
		}
	}
	text := strings.Repeat("a", MaxText)
	var buf bytes.Buffer
	if err := send(&buf, Request{Op: "write", Text: []byte(text)}); err != nil {
		t.Fatal(err)
	}
	var q Request
	if err := receive(&buf, &q); err != nil || string(q.Text) != text {
		t.Fatal(err)
	}
}
func TestSync(t *testing.T) {
	host, guest := "private", "existing"
	writes := 0
	clip := func(p *string) Clipboard {
		return Clipboard{Read: func(context.Context) (string, error) {
			if *p == "" {
				return "", io.EOF
			}
			return *p, nil
		}, NoText: io.EOF, Write: func(_ context.Context, v string) error { *p = v; writes++; return nil }}
	}
	gc := clip(&guest)
	a := Agent{Clipboard: &gc}
	call := func(q Request) (Reply, error) {
		q.V = Protocol
		r := a.handle(t.Context(), q)
		if r.Error != "" {
			return r, errors.New(r.Error)
		}
		return r, nil
	}
	var s Sync
	step := func() {
		t.Helper()
		if err := s.Step(t.Context(), clip(&host), call); err != nil {
			t.Fatal(err)
		}
	}
	step()
	host = "中文🌐\r\nline\r\n"
	step()
	step()
	if guest != "中文🌐\nline\n" || writes != 1 {
		t.Fatal(guest, writes)
	}
	guest = "返回\n第二行"
	step()
	step()
	if host != guest || writes != 2 {
		t.Fatal(host, writes)
	}
	guest = ""
	step()
	if host == "" || writes != 2 {
		t.Fatal("non-text cleared host")
	}
	host = "a"
	guest = "b"
	step()
	if writes != 2 {
		t.Fatal("concurrent edit overwritten")
	}
	s = Sync{}
	guest = "offline"
	step()
	if writes != 2 {
		t.Fatal("replayed on reconnect")
	}
	if _, err := call(Request{Op: "write", Expected: "wrong", Text: []byte("race")}); err == nil || guest != "offline" {
		t.Fatal("stale write")
	}
}
func TestSelectionRetry(t *testing.T) {
	var state Sync
	val := "before"
	writes := 0
	local := Clipboard{Read: func(context.Context) (string, error) { return val, nil }}
	call := func(q Request) (Reply, error) {
		if q.Op == "write" {
			writes++
			if string(q.Text) != "after" {
				t.Fatal("wrong selection")
			}
		}
		return Reply{}, nil
	}
	if err := state.Step(t.Context(), local, call); err != nil {
		t.Fatal(err)
	}
	val = strings.Repeat("a", MaxText+1)
	if err := state.Step(t.Context(), local, call); !errors.Is(err, ErrSelection) {
		t.Fatal(err)
	}
	val = "after"
	if err := state.Step(t.Context(), local, call); err != nil || writes != 1 {
		t.Fatal(err, writes)
	}
}
func TestNonTextDestination(t *testing.T) {
	other := errors.New("image")
	host := Clipboard{Read: func(context.Context) (string, error) { return "", other }, NonText: other}
	s := Sync{ready: true}
	if err := s.Step(t.Context(), host, func(Request) (Reply, error) { t.Fatal("read remote with non-text destination"); return Reply{}, nil }); !errors.Is(err, ErrSelection) {
		t.Fatal(err)
	}
	a := Agent{Clipboard: &host}
	if r := a.handle(t.Context(), Request{V: Protocol, Op: "write", Text: []byte("must not replace image")}); r.Error == "" {
		t.Fatal("overwrote non-text selection")
	}
}

func TestDesktopTransitionReconnects(t *testing.T) {
	for _, op := range []string{"hash", "read", "write"} {
		for _, duringWrite := range []bool{false, true} {
			if duringWrite && op != "write" {
				continue
			}
			a := Agent{Clipboard: &Clipboard{Read: func(context.Context) (string, error) {
				if duringWrite {
					return "before", nil
				}
				return "", ErrDesktop
			}, Write: func(context.Context, string) error { return ErrDesktop }}}
			q := Request{V: Protocol, Op: op}
			if op == "write" {
				q.Expected = digest([]byte("before"))
				q.Text = []byte("after")
			}
			var in, out bytes.Buffer
			if err := send(&in, a.handle(t.Context(), q)); err != nil {
				t.Fatal(err)
			}
			r, err := (Client{In: &in, Out: &out}).Call(q)
			if err == nil || errors.Is(err, ErrSelection) || r.Error != ErrDesktop.Error() {
				t.Fatal(op, r, err)
			}
		}
	}
}
