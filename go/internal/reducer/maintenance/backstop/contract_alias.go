// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backstop

import (
	"time"

	backstopcontract "github.com/eshu-hq/eshu/go/internal/contract/maint/backstop"
)

// ErrLeaseLost aliases the Layer 0 sentinel.
var ErrLeaseLost = backstopcontract.ErrLeaseLost

// Default bounds aliasing the Layer 0 definitions.
const (
	DefaultShardCount   = backstopcontract.DefaultShardCount
	DefaultWindowLimit  = backstopcontract.DefaultWindowLimit
	DefaultPollInterval = backstopcontract.DefaultPollInterval
	DefaultWorkers      = backstopcontract.DefaultWorkers
	DefaultLeaseTTL     = backstopcontract.DefaultLeaseTTL
)

const (
	defaultClaimTimeout   = 10 * time.Second
	defaultReleaseTimeout = 10 * time.Second
)

// Partition aliases the Layer 0 contract definition.
type Partition = backstopcontract.Partition

// DriftCandidate aliases the Layer 0 contract definition.
type DriftCandidate = backstopcontract.DriftCandidate

// CorpusState aliases the Layer 0 contract definition.
type CorpusState = backstopcontract.CorpusState

// WindowSnapshot aliases the Layer 0 contract definition.
type WindowSnapshot = backstopcontract.WindowSnapshot

// RepairResult aliases the Layer 0 contract definition.
type RepairResult = backstopcontract.RepairResult

// LeaseStore aliases the Layer 0 contract port.
type LeaseStore = backstopcontract.LeaseStore

// Store aliases the Layer 0 contract port.
type Store = backstopcontract.Store
