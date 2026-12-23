//go:build unix

package http

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// inheritSupported reports whether this platform offers inherited listening sockets. Tests on a
// supporting platform lower it to exercise the refusal another platform gives.
var inheritSupported = true

// duplicateForListener duplicates fd and marks the copy close-on-exec while holding the fork
// lock, so a child started by another goroutine cannot inherit the copy.
func duplicateForListener(fd int) (int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	dup, err := syscall.Dup(fd)
	if err != nil {
		return -1, err
	}
	syscall.CloseOnExec(dup)
	return dup, nil
}

// inheritListeningSocket returns a TCP listener on a duplicate of the listening socket open at
// fd, leaving fd open for the host. The returned listener owns only its own duplicate, and any
// intermediate descriptor or file is closed before it returns.
func inheritListeningSocket(fd int) (net.Listener, error) {
	dup, err := duplicateForListener(fd)
	if err != nil {
		return nil, fmt.Errorf("descriptor could not be duplicated: %w", err)
	}

	socketType, err := syscall.GetsockoptInt(dup, syscall.SOL_SOCKET, syscall.SO_TYPE)
	if err != nil {
		_ = syscall.Close(dup)
		return nil, fmt.Errorf("descriptor is not a socket: %w", err)
	}
	if socketType != syscall.SOCK_STREAM {
		_ = syscall.Close(dup)
		return nil, fmt.Errorf("socket is not a stream socket, so it cannot serve TCP listeners")
	}
	accepting, err := syscall.GetsockoptInt(dup, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	if err != nil {
		_ = syscall.Close(dup)
		return nil, fmt.Errorf("socket's listening state could not be read: %w", err)
	}
	if accepting == 0 {
		_ = syscall.Close(dup)
		return nil, fmt.Errorf("socket is not listening")
	}

	file := os.NewFile(uintptr(dup), "inherited-listener")
	if file == nil {
		_ = syscall.Close(dup)
		return nil, fmt.Errorf("duplicated descriptor could not be represented as a file")
	}
	socket, listenErr := net.FileListener(file)
	closeErr := file.Close()
	switch {
	case listenErr != nil:
		return nil, fmt.Errorf("descriptor could not be used as a listener: %w", listenErr)
	case closeErr != nil:
		_ = socket.Close()
		return nil, fmt.Errorf("intermediate descriptor could not be closed: %w", closeErr)
	}
	if _, ok := socket.(*net.TCPListener); !ok {
		network := socket.Addr().Network()
		_ = socket.Close()
		return nil, fmt.Errorf("listener is of network %q, not a TCP listener", network)
	}
	return socket, nil
}
