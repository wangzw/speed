//go:build !unix

package http

import (
	"errors"
	"net"
)

// inheritSupported reports whether this platform offers inherited listening sockets.
var inheritSupported = false

func inheritListeningSocket(_ int) (net.Listener, error) {
	return nil, errors.New("inheriting a listening socket is offered on Unix only")
}
