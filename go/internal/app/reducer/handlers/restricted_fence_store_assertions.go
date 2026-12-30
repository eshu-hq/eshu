// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
)

// Per-repo read-set waits (#10877): the production wiring composes the real
// relationship.RelationshipStore as the restricted loader, so these assertions
// pin store-to-interface satisfaction at compile time in the only package
// that imports both sides (postgres cannot import the reducer root without
// a cycle). A method-set drift that satisfies only test stubs would compile
// silently and disable fingerprint recording in production: the handlers
// fall back to the non-fingerprinted branch and the reopen gate reopens
// every succeeded item on every pass.
var (
	_ correlation.RestrictedCorpusFencedResolvedRelationshipLoader              = (*pgrel.RelationshipStore)(nil)
	_ correlation.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader = (*pgrel.RelationshipStore)(nil)
	_ service.RestrictedCorpusFencedResolvedRelationshipLoader                  = (*pgrel.RelationshipStore)(nil)
	_ service.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader     = (*pgrel.RelationshipStore)(nil)
)
