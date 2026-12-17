// Package qmp implements the local lifecycle and capture subset of QMP. There is no
// TCP listener, arbitrary execute endpoint, or guest-input API.
package qmp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

type Client struct {
	conn io.ReadWriteCloser
	dec  *json.Decoder
	enc  *json.Encoder
	mu   sync.Mutex
	seq  int
}

// Connect consumes the greeting and negotiates capabilities. Closing the stream
// on cancellation also bounds a stalled greeting or command on Windows pipes.
func Connect(ctx context.Context, conn io.ReadWriteCloser) (*Client, error) {
	c := &Client{conn: conn, dec: json.NewDecoder(io.LimitReader(conn, 8<<20)), enc: json.NewEncoder(conn)}
	var greeting map[string]json.RawMessage
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err := c.dec.Decode(&greeting)
	stop()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if len(greeting["QMP"]) == 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("missing QMP greeting")
	}
	if err := c.execute(ctx, "qmp_capabilities", nil); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) execute(ctx context.Context, command string, out any) error {
	return c.request(ctx, command, nil, out)
}
func (c *Client) ScreenDump(ctx context.Context, path string) error {
	return c.request(ctx, "screendump", map[string]string{"filename": path}, nil)
}
func (c *Client) request(ctx context.Context, command string, args map[string]string, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.conn.Close() })
	defer stop()
	c.seq++
	msg := map[string]any{"execute": command, "id": c.seq}
	if args != nil {
		msg["arguments"] = args
	}
	if err := c.enc.Encode(msg); err != nil {
		return err
	}
	for {
		var response struct {
			ID     int             `json:"id"`
			Return json.RawMessage `json:"return"`
			Error  *struct {
				Class string `json:"class"`
				Desc  string `json:"desc"`
			} `json:"error"`
			Event string `json:"event"`
		}
		if err := c.dec.Decode(&response); err != nil {
			return err
		}
		if response.Event != "" {
			continue
		}
		if response.ID != c.seq {
			return fmt.Errorf("QMP response identity mismatch")
		}
		if response.Error != nil {
			return fmt.Errorf("QMP %s: %s", response.Error.Class, response.Error.Desc)
		}
		if len(response.Return) == 0 {
			return fmt.Errorf("QMP response missing return")
		}
		if out != nil {
			return json.Unmarshal(response.Return, out)
		}
		return nil
	}
}

func (c *Client) Status(ctx context.Context) (string, error) {
	var result struct {
		Status string `json:"status"`
	}
	err := c.execute(ctx, "query-status", &result)
	return result.Status, err
}
func (c *Client) Powerdown(ctx context.Context) error { return c.execute(ctx, "system_powerdown", nil) }
