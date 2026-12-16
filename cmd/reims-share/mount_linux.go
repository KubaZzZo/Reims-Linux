package main

import (
	"context"
	"reims-linux/internal/share"
)

func mount(ctx context.Context, c *share.Client, name, target string) error {
	return c.Mount(ctx, name, target)
}
