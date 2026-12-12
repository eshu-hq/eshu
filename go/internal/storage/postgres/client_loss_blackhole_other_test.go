// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !linux

package postgres

import (
	"errors"
	"net"
)

// dropInbound is only implemented on Linux; the proof that needs it skips
// elsewhere.
func dropInbound(net.Conn) error {
	return errors.New("dropping inbound packets is only implemented on linux")
}
