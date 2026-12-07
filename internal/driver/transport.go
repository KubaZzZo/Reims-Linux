package driver

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"reims-linux/internal/qmp"
)

func DialLocalQMP(ctx context.Context, path string, pid int) (Control, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) != "qmp.sock" || pid <= 0 {
		return nil, fmt.Errorf("invalid owned QMP identity")
	}
	var last error
	for {
		st, err := os.Lstat(path)
		if err == nil && st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("QMP path is not a local socket")
		}
		if err == nil {
			cwd, err := os.Getwd()
			if err != nil {
				return nil, err
			}
			address, err := localSocketAddress(cwd, path)
			if err != nil {
				return nil, err
			}
			conn, err := (&net.Dialer{}).DialContext(ctx, "unix", address)
			if err == nil {
				return qmp.Connect(ctx, conn)
			}
			last = err
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("local QMP unavailable (%v): %w", last, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// AF_UNIX limits the address string, not the resolved filesystem path. Prefer
// the absolute path; a fixed relative path avoids unnecessary MAX_PATH issues
// without changing the process-wide working directory.
func localSocketAddress(base, path string) (string, error) {
	if len([]byte(path)) <= 100 {
		return path, nil
	}
	if rel, err := filepath.Rel(base, path); err == nil && len([]byte(rel)) <= 100 {
		return rel, nil
	}
	return "", fmt.Errorf("local QMP address exceeds 100 UTF-8 bytes; choose a shorter host data/runtime root")
}
