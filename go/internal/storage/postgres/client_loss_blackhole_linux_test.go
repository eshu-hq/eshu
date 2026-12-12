// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// waitSendAcked blocks until the kernel has received ACKs for every byte the
// client wrote to conn (TCP_INFO.Unacked == 0 and SIOCOUTQ == 0). Without this,
// silencing inbound traffic before the peer's delayed ACK (~40ms on Linux)
// arrives forces the client kernel to retransmit the last write repeatedly;
// each duplicate segment resets the server's keepalive idle timer.
func waitSendAcked(ctx context.Context, conn net.Conn) error {
	syscallConn, ok := conn.(syscall.Conn)
	if !ok {
		return fmt.Errorf("connection %T exposes no file descriptor", conn)
	}
	raw, err := syscallConn.SyscallConn()
	if err != nil {
		return fmt.Errorf("raw connection: %w", err)
	}
	for {
		var unacked uint32
		var outq int
		var sockErr error
		controlErr := raw.Control(func(fd uintptr) {
			info, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
			if err != nil {
				sockErr = err
				return
			}
			unacked = info.Unacked
			outq, sockErr = unix.IoctlGetInt(int(fd), unix.TIOCOUTQ)
		})
		if err := errors.Join(controlErr, sockErr); err != nil {
			return fmt.Errorf("check client send queue: %w", err)
		}
		if unacked == 0 && outq == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for peer ACK (unacked=%d outq=%d): %w", unacked, outq, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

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
