//go:build !windows

package debugpipe

import (
	"context"
	"errors"
	"net"
)

var errUnsupported = errors.New("debugpipe: Windows named pipes are required")

func Listen(id string) (net.Listener, error) {
	if _, err := pipeName(id); err != nil {
		return nil, err
	}
	return nil, errUnsupported
}
func Dial(ctx context.Context, id string) (net.Conn, error) {
	if _, err := pipeName(id); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errUnsupported
}
