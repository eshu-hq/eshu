// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !linux

package postgres

import (
	"context"
	"errors"
	"net"
)

// waitSendAcked is only implemented on Linux; the proof that needs it skips
// elsewhere.
func waitSendAcked(context.Context, net.Conn) error {
	return errors.New("waiting for TCP send ACKs is only implemented on linux")
}

// dropInbound is only implemented on Linux; the proof that needs it skips
// elsewhere.
func dropInbound(net.Conn) error {
	return errors.New("dropping inbound packets is only implemented on linux")
}
