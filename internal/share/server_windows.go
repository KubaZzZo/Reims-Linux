package share

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// Serve owns the listener and all pinned handles until shutdown.
func Serve(ctx context.Context, addr, keys string, folders []Folder) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !localIP(ap.Addr().String()) || ap.Port() == 0 {
		return errors.New("specify a loopback or private IP and port")
	}
	s, closeRoots, err := server(keys, folders)
	if err != nil {
		return err
	}
	defer closeRoots()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveTLS(ctx, s, ln, 15*time.Second)
}

func serveTLS(ctx context.Context, s *http.Server, ln net.Listener, grace time.Duration) error {
	// Close interrupts network I/O but does not join handlers. Keep the pinned
	// roots alive until every operation has committed or cleaned up its staging file.
	var active sync.RWMutex
	handler := s.Handler
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.RLock()
		defer active.RUnlock()
		if handler == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	})
	defer func() {
		active.Lock()
		handler = nil
		active.Unlock()
	}()
	done := make(chan error, 1)
	go func() { done <- s.ServeTLS(ln, "", "") }()
	select {
	case err := <-done:
		return errors.Join(err, s.Close())
	case <-ctx.Done():
		deadline, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		err := s.Shutdown(deadline)
		if err != nil {
			err = errors.Join(fmt.Errorf("share shutdown interrupted transfers, verify pending writes: %w", err), s.Close())
		}
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			return errors.Join(err, serveErr)
		}
		return err
	}
}

func server(keys string, folders []Folder) (*http.Server, func(), error) {
	private, err := pin(keys)
	if err != nil {
		return nil, nil, err
	}
	defer private.close()
	cfg, err := credentials(keys, true)
	if err != nil {
		return nil, nil, err
	}
	e, err := authorize(folders, private)
	if err != nil {
		return nil, nil, err
	}
	return &http.Server{Handler: e, TLSConfig: cfg, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, ReadTimeout: time.Hour, WriteTimeout: time.Hour, MaxHeaderBytes: 32 << 10}, e.close, nil
}
