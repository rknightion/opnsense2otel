// Package udpbuffer configures and checks kernel receive buffers for UDP sockets.
package udpbuffer

import (
	"fmt"
	"log/slog"
	"math"
	"net"
	"runtime"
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

// BufferSocket provides the socket operations needed to set and verify SO_RCVBUF.
type BufferSocket interface {
	SetReadBuffer(int) error
	ReadBuffer() (int, error)
}

// Configure requests a positive receive-buffer size in bytes and returns the
// kernel's effective size. It warns on fallback or a silently clamped size.
func Configure(socket BufferSocket, requested int, log *slog.Logger) (int, error) {
	if log == nil {
		log = slog.Default()
	}
	accepted := requested
	if refusal := socket.SetReadBuffer(requested); refusal != nil {
		// FreeBSD can reject oversized requests instead of clamping them.
		// Keep the first error if no smaller request succeeds.
		const floor = 64 << 10
		for {
			accepted /= 2
			if accepted < floor {
				return 0, fmt.Errorf("set UDP receive buffer to %d bytes: %w", requested, refusal)
			}
			if socket.SetReadBuffer(accepted) == nil {
				break
			}
		}
		attrs := []any{"requested_bytes", requested, "accepted_bytes", accepted, "err", refusal}
		switch runtime.GOOS {
		case "freebsd":
			attrs = append(attrs, "limit_setting", "kern.ipc.maxsockbuf")
		case "linux":
			attrs = append(attrs, "limit_setting", "net.core.rmem_max")
		}
		log.Warn("kernel refused requested UDP receive buffer; falling back to a smaller size", attrs...)
	}

	effective, err := socket.ReadBuffer()
	if err != nil {
		return 0, fmt.Errorf("read effective UDP receive buffer after requesting %d bytes: %w", requested, err)
	}
	if effective < MinimumEffectiveSize(accepted, runtime.GOOS) {
		attrs := []any{"requested_bytes", accepted, "effective_bytes", effective}
		if runtime.GOOS == "linux" {
			attrs = append(attrs, "limit_setting", "net.core.rmem_max")
		}
		log.Warn("UDP receive buffer was clamped; raise the host socket receive-buffer limit", attrs...)
	}
	return effective, nil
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
