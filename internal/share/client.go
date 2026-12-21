package share

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Client is safe for concurrent transfers to one paired host.
type Client struct {
	base, keys string
	http       *http.Client
}

// A connection started during an outage can stay in SYN-SENT even after
// the host is back. Only clients that retry should abandon that dial early.
const reconnectTimeout = 3 * time.Second

func NewClient(addr, keys string) (*Client, error) {
	return newClient(addr, keys, 0)
}

// NewPollingClient bounds connection establishment, not the file transfer.
func NewPollingClient(addr, keys string) (*Client, error) {
	return newClient(addr, keys, reconnectTimeout)
}

func newClient(addr, keys string, dialTimeout time.Duration) (*Client, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || !localIP(ap.Addr().String()) || ap.Port() == 0 {
		return nil, errors.New("expected private or loopback IP and port")
	}
	cfg, err := credentials(keys, false)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{TLSClientConfig: cfg, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute, DisableCompression: true}
	if dialTimeout > 0 {
		tr.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	}
	return &Client{base: "https://" + ap.String() + "/", keys: keys, http: &http.Client{
		Transport: tr, Timeout: time.Hour,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

// Paths are literal relative names, never URLs. Empty means list grants.
func (c *Client) request(ctx context.Context, method, path string, src io.Reader) (*http.Request, error) {
	if path == "" && method != "PROPFIND" || path != "" && (path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, `\:`)) {
		return nil, errors.New("invalid relative path")
	}
	u := url.URL{Path: path}
	return http.NewRequestWithContext(ctx, method, c.base+u.EscapedPath(), src)
}

type Entry struct {
	Path                string
	Directory, Writable bool
	Size                int64
}

func (c *Client) List(ctx context.Context, path string) ([]Entry, error) {
	r, err := c.request(ctx, "PROPFIND", path, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Depth", "1")
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, fmt.Errorf("list: %s", resp.Status)
	}
	var m multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, err
	}
	if len(m.Responses) == 0 || m.Responses[0].Props.Collection == nil {
		return nil, errors.New("expected a directory")
	}
	entries := make([]Entry, 0, len(m.Responses)-1)
	for _, item := range m.Responses[1:] {
		name, err := url.PathUnescape(strings.Trim(item.Href, "/"))
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{name, item.Props.Collection != nil, item.Props.Writable, item.Props.Size})
	}
	return entries, nil
}

// ErrGetConflict indicates that the host returned HTTP 409 for a read.
var ErrGetConflict = errors.New("get: 409 Conflict")

func (c *Client) Get(ctx context.Context, path string, dst io.Writer) error {
	r, err := c.request(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("get: %s: %w", resp.Status, fs.ErrNotExist)
	}
	if resp.StatusCode == http.StatusConflict {
		return ErrGetConflict
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("get: %s", resp.Status)
	}
	_, err = io.Copy(dst, resp.Body)
	return err
}

// Put requires an explicit opt-in to replace an existing file. LimitReader
// keeps the caller's reader open and ContentLength detects a short input.
func (c *Client) Put(ctx context.Context, path string, src io.Reader, size int64, replace bool) error {
	if size < 0 {
		return errors.New("negative file size")
	}
	var body io.Reader = http.NoBody
	if size != 0 {
		body = io.LimitReader(src, size)
	}
	r, err := c.request(ctx, "PUT", path, body)
	if err != nil {
		return err
	}
	r.ContentLength = size
	if !replace {
		r.Header.Set("If-None-Match", "*")
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("put: %s", resp.Status)
	}
	return nil
}
