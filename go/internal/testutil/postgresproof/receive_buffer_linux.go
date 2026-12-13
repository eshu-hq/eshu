// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// receiveBufferReadable reports whether readReceiveBuffer and readRmemMax
// return kernel values on this platform.
const receiveBufferReadable = true

// readReceiveBuffer returns the SO_RCVBUF value the kernel holds for conn.
func readReceiveBuffer(conn *net.TCPConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("syscall conn: %w", err)
	}
	var value int
	var optErr error
	if err := raw.Control(func(fd uintptr) {
		value, optErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF)
	}); err != nil {
		return 0, fmt.Errorf("control socket: %w", err)
	}
	if optErr != nil {
		return 0, fmt.Errorf("getsockopt SO_RCVBUF: %w", optErr)
	}
	return value, nil
}

// readRmemMax returns net.core.rmem_max, or 0 when it is not readable (some
// network namespaces do not expose it). The read-back value still shows a cap.
func readRmemMax() int {
	data, err := os.ReadFile("/proc/sys/net/core/rmem_max")
	if err != nil {
		return 0
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}
	return value
}
