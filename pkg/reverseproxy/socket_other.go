//go:build !unix

package reverseproxy

import (
	"context"
	"errors"
	"net"
)

// ListenUnix cannot enforce Unix directory and socket permissions here.
func ListenUnix(context.Context, string) (net.Listener, error) {
	return nil, errors.New("trusted Unix sockets require a Unix system")
}
