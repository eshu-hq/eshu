// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import (
	factloadcontract "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// FactLoader loads fact envelopes for one scope generation.
type FactLoader = factloadcontract.FactLoader[facts.Envelope]
