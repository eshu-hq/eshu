// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !linux

package postgresproof

import "net"

const receiveBufferReadable = false

func readReceiveBuffer(*net.TCPConn) (int, error) { return 0, nil }

func readRmemMax() int { return 0 }
