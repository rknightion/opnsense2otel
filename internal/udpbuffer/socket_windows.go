//go:build windows

package udpbuffer

import "syscall"

type socketFD = syscall.Handle
