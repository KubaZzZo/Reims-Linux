package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"reims-linux/internal/share"
)

func TestVerifyWait(t *testing.T) {
	for _, scenario := range []string{"recover", "changed", "denied", "cancel", "stalled", "probe denied", "probe certificate", "probe canceled", "probe source changed"} {
		t.Run(scenario, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source")
			if err := os.WriteFile(path, []byte("latest"), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var out bytes.Buffer
				calls := 0
				get := func(req context.Context, remote string, dst io.Writer) error {
					calls++
					if remote != "work/file" || calls > 5 {
						t.Fatal(remote, calls)
					}
					switch scenario {
					case "recover", "probe denied", "probe certificate", "probe canceled", "probe source changed":
						switch calls {
						case 1:
							return &net.OpError{Op: "dial", Err: errors.New("offline")}
						case 2:
							return os.ErrNotExist
						case 3:
							io.WriteString(dst, "lat")
							return io.ErrUnexpectedEOF
						case 4:
							_, err := io.WriteString(dst, "older!")
							return err
						case 5:
							switch scenario {
							case "probe denied":
								return os.ErrPermission
							case "probe certificate":
								return x509.UnknownAuthorityError{}
							case "probe canceled":
								cancel()
								return share.ErrGetConflict
							case "probe source changed":
								if err := os.WriteFile(path, []byte("revised"), 0600); err != nil {
									t.Fatal(err)
								}
								return share.ErrGetConflict
							}
						}
					case "changed":
						if calls == 1 {
							return os.ErrNotExist
						}
						if err := os.WriteFile(path, []byte("revised"), 0600); err != nil {
							t.Fatal(err)
						}
					case "denied":
						return os.ErrPermission
					case "cancel":
						time.AfterFunc(time.Millisecond, cancel)
						return os.ErrNotExist
					case "stalled":
						<-req.Done()
						return req.Err()
					}
					_, err := io.WriteString(dst, "latest")
					return err
				}
				err := verifyFile(ctx, get, f, st, "work/file", 10*time.Second, &out)
				if scenario != "recover" && (err == nil || out.Len() != 0) {
					t.Fatalf("unexpected confirmation: %v %q", err, out.String())
				}
				switch scenario {
				case "recover":
					if err != nil || calls != 5 || out.String() != fmt.Sprintf("sha256 %x  6 bytes\n", sha256.Sum256([]byte("latest"))) {
						t.Fatal(err, calls, out.String())
					}
				case "changed":
					if calls != 2 || !strings.Contains(err.Error(), "本地文件发生变化") {
						t.Fatal(err, calls)
					}
				case "probe denied", "probe certificate", "probe canceled", "probe source changed":
					var certErr x509.UnknownAuthorityError
					if calls != 5 || scenario == "probe denied" && !errors.Is(err, os.ErrPermission) ||
						scenario == "probe certificate" && !errors.As(err, &certErr) ||
						scenario == "probe canceled" && !errors.Is(err, context.Canceled) ||
						scenario == "probe source changed" && !strings.Contains(err.Error(), "本地文件发生变化") {
						t.Fatal(err, calls)
					}
				default:
					want := map[string]error{"denied": os.ErrPermission, "cancel": context.Canceled, "stalled": context.DeadlineExceeded}
					if calls != 1 || !errors.Is(err, want[scenario]) {
						t.Fatal(err, calls)
					}
				}
			})
		})
	}
}

func TestVerifyLateWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"stale", "stalled probe", "conflict"} {
		t.Run(scenario, func(t *testing.T) {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var polls []int64
				get := func(ctx context.Context, _ string, dst io.Writer) error {
					ms := time.Since(start).Milliseconds()
					polls = append(polls, ms)
					switch {
					case ms < 2320:
						return os.ErrNotExist
					case scenario == "conflict" && ms == 5000:
						return fmt.Errorf("busy: %w", share.ErrGetConflict)
					case scenario == "conflict" && ms >= 6000:
						_, err := io.WriteString(dst, "new")
						return err
					case ms < 7279:
						if scenario == "stalled probe" && ms > 3500 {
							<-ctx.Done()
							return ctx.Err()
						}
						_, err := io.WriteString(dst, "old")
						return err
					}
					_, err := io.WriteString(dst, "new")
					return err
				}
				var out bytes.Buffer
				err := verifyFile(t.Context(), get, f, st, "work/file", 10*time.Second, &out)
				if err != nil || !slices.Equal(polls, []int64{0, 500, 1500, 3500, 5000, 7500}) || out.String() != fmt.Sprintf("sha256 %x  3 bytes\n", sha256.Sum256([]byte("new"))) {
					t.Fatalf("polls (ms) %v, output %q, error %v", polls, out.String(), err)
				}
			})
		})
	}
}

func TestVerifyRecoveryBackoff(t *testing.T) {
	const small = 1 << 20
	for _, tc := range []struct {
		name                string
		local, remote       int
		afterRecovery, next time.Duration
	}{
		{"small", small, small, 1500 * time.Millisecond, 2500 * time.Millisecond},
		{"large local", small + 1, 8, 4 * time.Second, 5 * time.Second},
		{"large remote", 8, small + 1, 4 * time.Second, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source")
			data := bytes.Repeat([]byte{'a'}, tc.local)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				var gaps []time.Duration
				last := time.Now()
				get := func(_ context.Context, _ string, dst io.Writer) error {
					gaps = append(gaps, time.Since(last))
					last = time.Now()
					switch len(gaps) {
					case 1, 2, 3:
						return &net.OpError{Op: "dial", Err: errors.New("offline")}
					case 4, 5:
						_, err := dst.Write(bytes.Repeat([]byte{'b'}, tc.remote))
						return err
					}
					time.Sleep(6 * time.Second) // Slow but valid download.
					_, err := dst.Write(data)
					return err
				}
				var out bytes.Buffer
				if err := verifyFile(t.Context(), get, f, st, "work/file", 20*time.Second, &out); err != nil {
					t.Fatal(err)
				}
				want := []time.Duration{0, 500 * time.Millisecond, time.Second, 2 * time.Second, tc.afterRecovery, tc.next}
				if !slices.Equal(gaps, want) || out.String() != fmt.Sprintf("sha256 %x  %d bytes\n", sha256.Sum256(data), len(data)) {
					t.Fatalf("gaps %v, want %v, output %q", gaps, want, out.String())
				}
			})
		})
	}
}
