// Package udpbuffer provides kernel receive-buffer read-back and comparison for UDP sockets.
package udpbuffer

import (
	"math"
	"net"
	"syscall"
)

// Socket adds receive-buffer read-back to a UDP connection.
type Socket struct{ *net.UDPConn }

// ReadBuffer returns the effective SO_RCVBUF value as reported by the kernel.
func (s Socket) ReadBuffer() (int, error) {
	raw, err := s.SyscallConn()
	if err != nil {
		return 0, err
	}
	var value int
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		value, controlErr = syscall.GetsockoptInt(socketFD(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	}); err != nil {
		return 0, err
	}
	return value, controlErr
}

// MinimumEffectiveSize returns the read-back threshold for an unclamped request.
// Linux doubles SO_RCVBUF on read-back, so double the threshold without overflowing.
func MinimumEffectiveSize(requested int, goos string) int {
	if goos != "linux" {
		return requested
	}
	if requested > math.MaxInt/2 {
		return math.MaxInt
	}
	return requested * 2
}
