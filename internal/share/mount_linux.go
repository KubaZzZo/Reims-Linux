package share

import (
	"context"
	"os/exec"
	"syscall"
)

// Mount hands the foreground process and its signals to rclone.
func (c *Client) Mount(ctx context.Context, name, target string) error {
	bin, err := exec.LookPath("rclone")
	if err != nil {
		return err
	}
	args, err := c.mountArgs(ctx, name, target)
	if err != nil {
		return err
	}
	return syscall.Exec(bin, append([]string{bin}, args...), mountEnv())
}
