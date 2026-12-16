package share

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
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
	done := make(chan error, 1)
	go func() { done <- s.ServeTLS(ln, "", "") }()
	select {
	case err = <-done:
	case <-ctx.Done():
		err = s.Shutdown(context.Background())
		<-done
	}
	return err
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
