// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !ifafaultinjection

package ifa

import (
	"github.com/eshu-hq/eshu/go/internal/reducer"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// LeaseExpiryBarrier has no behavior outside the fault-injection build.
type LeaseExpiryBarrier struct{}

func newIfaLeaseExpiryBarrier(_ func(string) string) (*LeaseExpiryBarrier, error) {
	return nil, nil
}

// WrapGraph returns inner unchanged when fault-injection builds are disabled.
func (*LeaseExpiryBarrier) WrapGraph(inner sourcecypher.Executor) sourcecypher.Executor {
	return inner
}

// WrapReducer returns inner unchanged when fault-injection builds are disabled.
func (*LeaseExpiryBarrier) WrapReducer(inner reducer.Executor) reducer.Executor {
	return inner
}
