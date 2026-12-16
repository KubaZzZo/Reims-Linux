package driver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reims-linux/internal/testutil"
	"syscall"
	"testing"
)

func TestVMDirectoryFinalization(t *testing.T) {
	for _, scenario := range []string{"transient", "foreign", "replaced", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			dir := filepath.Join(testutil.TempDir(t), "vm")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			original, err := os.Lstat(dir)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			d := Driver{remove: func(path string) error {
				if path != dir {
					t.Fatal(path)
				}
				calls++
				if calls > 1 {
					return os.Remove(dir)
				}
				switch scenario {
				case "foreign":
					if err := os.WriteFile(filepath.Join(dir, "new"), []byte("keep"), 0600); err != nil {
						t.Fatal(err)
					}
				case "replaced":
					if err := os.Rename(dir, dir+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
				case "canceled":
					cancel()
				}
				return &os.PathError{Op: "remove", Path: dir, Err: syscall.ERROR_DIR_NOT_EMPTY}
			}}
			err = d.removeVMDir(ctx, dir, original)
			if scenario == "transient" {
				if err != nil || calls != 2 {
					t.Fatal(calls, err)
				}
				return
			}
			if err == nil {
				t.Fatal("unexpected success")
			}
			if scenario == "foreign" {
				b, e := os.ReadFile(filepath.Join(dir, "new"))
				if e != nil || string(b) != "keep" || calls != 6 {
					t.Fatal(calls, e)
				}
				return
			}
			if calls != 1 {
				t.Fatal(calls)
			}
			if scenario == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, e := os.Stat(dir); e != nil {
				t.Fatal(e)
			}
		})
	}
}
