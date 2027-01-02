// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factscode "github.com/eshu-hq/eshu/go/internal/facts/code"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

const projectorPersistedVersionlessSchemaVersion = factenvelope.PersistedVersionlessSchemaVersion

// ValidateFactSchemaVersion rejects a core-owned fact that carries an
// unsupported schema version before it is projected. It gates every core fact
// family uniformly through the central facts schema-version registry
// (facts.ValidateSchemaVersion) instead of the previous per-family validators,
// so a new versioned family is covered automatically. Fact kinds core does not
// own a versioned schema for — including out-of-tree component facts — pass
// through unchanged.
func ValidateFactSchemaVersion(fact facts.Envelope) error {
	if err := validateCodegraphFactSchemaVersion(fact); err != nil {
		return fmt.Errorf("fact %q: %w", fact.FactID, err)
	}
	if isVersionlessCodeDataflowTransition(fact) {
		return nil
	}
	if err := facts.ValidateSchemaVersion(fact.FactKind, fact.SchemaVersion); err != nil {
		return fmt.Errorf("fact %q: %w", fact.FactID, err)
	}
	return nil
}

// isVersionlessCodeDataflowTransition admits collector-emitted "" and
// Postgres-persisted "0.0.0" schema versions for the six code_dataflow kinds
// during the #13821 transition window so historical persisted rows can be
// re-projected without failing schema-version admission. Any non-empty,
// non-"0.0.0" version continues through facts.ValidateSchemaVersion so "1.0.0"
// is accepted and unsupported versions (such as "2.0.0" or "1.1.0") fail closed.
func isVersionlessCodeDataflowTransition(fact facts.Envelope) bool {
	if _, ok := factscode.DataflowSchemaVersion(strings.TrimSpace(fact.FactKind)); !ok {
		return false
	}
	switch strings.TrimSpace(fact.SchemaVersion) {
	case "", projectorPersistedVersionlessSchemaVersion:
		return true
	default:
		return false
	}
}

func validateCodegraphFactSchemaVersion(fact facts.Envelope) error {
	switch NormalizeFactKind(fact.FactKind) {
	case factschema.FactKindCodegraphFile, factschema.FactKindCodegraphRepository:
	default:
		return nil
	}

	version := strings.TrimSpace(fact.SchemaVersion)
	// "" is a collector-emitted version-less fact; projectorPersistedVersionlessSchemaVersion
	// ("0.0.0") is the sentinel the Postgres persist layer stamps for one
	// (payloadstore.EmptyToDefault, called from facts/streaming/streaming.go). The git collector emits file and
	// repository facts with no SchemaVersion, so a fact LOADED for projection
	// carries "0.0.0" — the admission gate must accept it, mirroring the decode
	// adapter's factschemaEnvelope normalization and the reducer's #4753 fix.
	// Rejecting it here (as #4899 did) dead-letters every real version-less
	// file/repository fact before projection, so no generation ever activates.
	if version == "" || version == projectorPersistedVersionlessSchemaVersion || strings.HasPrefix(version, "1.") {
		return nil
	}
	return fmt.Errorf("%w: %q", factschema.ErrUnsupportedSchemaMajor, version)
}
