// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// dropInbound makes the kernel discard every packet the peer sends to conn from
// now on, without a FIN or a reset: a minimum TTL of 255 is above any hop count
// the peer's packets arrive with. To the peer this is a client whose host or
// network died. It needs no privilege.
func dropInbound(conn net.Conn) error {
	syscallConn, ok := conn.(syscall.Conn)
	if !ok {
		return fmt.Errorf("connection %T exposes no file descriptor", conn)
	}
	raw, err := syscallConn.SyscallConn()
	if err != nil {
		return fmt.Errorf("raw connection: %w", err)
	}
	level, option := unix.IPPROTO_IP, unix.IP_MINTTL
	if address, ok := conn.RemoteAddr().(*net.TCPAddr); ok && address.IP.To4() == nil {
		level, option = unix.IPPROTO_IPV6, unix.IPV6_MINHOPCOUNT
	}
	var setErr error
	controlErr := raw.Control(func(fd uintptr) {
		setErr = unix.SetsockoptInt(int(fd), level, option, 255)
	})
	if err := errors.Join(controlErr, setErr); err != nil {
		return fmt.Errorf("set minimum TTL: %w", err)
	}
	return nil
}
