// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

// TestNonCountingReducerRetryFailureClassesReturnsACopy pins the accessor's
// copy contract: both claim paths derive their retry-budget exemption from
// nonCountingReducerRetryFailureClasses, so a caller that writes into the
// returned slice must not be able to change the set, what a later call
// returns, or what IsNonCountingReducerRetryFailureClass answers.
func TestNonCountingReducerRetryFailureClassesReturnsACopy(t *testing.T) {
	t.Parallel()

	original := NonCountingReducerRetryFailureClasses()
	if len(original) == 0 {
		t.Fatal("NonCountingReducerRetryFailureClasses() returned no classes")
	}
	want := slices.Clone(original)
	firstClass := want[0]

	const overwritten = "caller_overwrote_this_class"
	original[0] = overwritten

	if got := NonCountingReducerRetryFailureClasses(); !slices.Equal(got, want) {
		t.Fatalf("second call after mutating the first result = %v, want %v", got, want)
	}
	if !IsNonCountingReducerRetryFailureClass(firstClass) {
		t.Fatalf("IsNonCountingReducerRetryFailureClass(%q) = false after a caller overwrote its copy", firstClass)
	}
	if IsNonCountingReducerRetryFailureClass(overwritten) {
		t.Fatalf("IsNonCountingReducerRetryFailureClass(%q) = true; the caller's write reached the shared set", overwritten)
	}
}

func isSafeReadinessSQLLiteral(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '_' && c != ':' {
			return false
		}
	}
	return true
}

func validateReducerClaimReadinessSpecs(specs []pgshared.ReducerClaimReadinessSpec) []string {
	validGateClasses := map[string]bool{
		readinessGateClassCloudResourceUID:          true,
		readinessGateClassKubernetesWorkloadUID:     true,
		readinessGateClassSecurityGroupReachability: true,
		readinessGateClassEC2ScopePrefix:            true,
	}
	var violations []string
	seen := make(map[reducercontract.Domain]bool, len(specs))
	for _, spec := range specs {
		if strings.TrimSpace(string(spec.Domain)) == "" {
			violations = append(violations, "spec has empty domain")
			continue
		}
		if !isSafeReadinessSQLLiteral(string(spec.Domain)) {
			violations = append(violations, fmt.Sprintf("domain %q contains disallowed SQL literal characters", spec.Domain))
		}
		if seen[spec.Domain] {
			violations = append(violations, fmt.Sprintf("duplicate domain %q", spec.Domain))
		}
		seen[spec.Domain] = true
		if len(spec.Requirements) == 0 {
			violations = append(violations, fmt.Sprintf("domain %q has zero requirements", spec.Domain))
		}
		if !validGateClasses[spec.GateClass] {
			violations = append(violations, fmt.Sprintf("domain %q has unknown gateClass %q", spec.Domain, spec.GateClass))
		}
		if spec.AcceptanceUnitSource != readinessAcceptancePayloadEntityKey &&
			spec.AcceptanceUnitSource != readinessAcceptanceScopePrefix {
			violations = append(violations, fmt.Sprintf("domain %q has unknown acceptanceUnitSource %q", spec.Domain, spec.AcceptanceUnitSource))
		}
		for i, req := range spec.Requirements {
			if strings.TrimSpace(string(req.Keyspace)) == "" || strings.TrimSpace(string(req.Phase)) == "" {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d has blank keyspace/phase", spec.Domain, i))
			}
			if !isSafeReadinessSQLLiteral(string(req.Keyspace)) || !isSafeReadinessSQLLiteral(string(req.Phase)) {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d has disallowed SQL literal characters", spec.Domain, i))
			}
			hasPrefix := req.AcceptanceUnitPrefix != ""
			if hasPrefix && !isSafeReadinessSQLLiteral(req.AcceptanceUnitPrefix) {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d acceptanceUnitPrefix %q contains disallowed SQL literal characters", spec.Domain, i, req.AcceptanceUnitPrefix))
			}
			if spec.AcceptanceUnitSource == readinessAcceptanceScopePrefix && !hasPrefix {
				violations = append(violations, fmt.Sprintf("domain %q scope_prefix requirement %d has empty acceptanceUnitPrefix", spec.Domain, i))
			}
			if spec.AcceptanceUnitSource == readinessAcceptancePayloadEntityKey && hasPrefix {
				violations = append(violations, fmt.Sprintf("domain %q payload_entity_key requirement %d has non-empty acceptanceUnitPrefix %q", spec.Domain, i, req.AcceptanceUnitPrefix))
			}
		}
	}
	return violations
}

func parseReadinessSQLRows(t *testing.T, sql string) (rows int, domains map[string]bool) {
	t.Helper()
	domains = map[string]bool{}
	for _, line := range strings.Split(sql, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "('") {
			continue
		}
		end := strings.Index(line[2:], "'")
		if end < 0 {
			t.Fatalf("malformed VALUES line %q", line)
		}
		domains[line[2:2+end]] = true
		rows++
	}
	return rows, domains
}

// TestClaimReadinessSpecsSingleSourceInvariants pins the single typed Go table
// backing both reducerClaimReadinessDomainsSQL and
// reducerClaimReadinessRequirementsSQL so claim gating and status blockage
// cannot drift apart.
func TestClaimReadinessSpecsSingleSourceInvariants(t *testing.T) {
	t.Parallel()

	if violations := validateReducerClaimReadinessSpecs(pgshared.ReducerClaimReadinessSpecs); len(violations) != 0 {
		t.Fatalf("pgshared.ReducerClaimReadinessSpecs invariant violations:\n  %s", strings.Join(violations, "\n  "))
	}

	domainRows, domainSet := parseReadinessSQLRows(t, reducerClaimReadinessDomainsSQL())
	reqRows, reqSet := parseReadinessSQLRows(t, reducerClaimReadinessRequirementsSQL())
	if domainRows != 23 {
		t.Fatalf("reducerClaimReadinessDomainsSQL row count = %d, want 23", domainRows)
	}
	if reqRows != 27 {
		t.Fatalf("reducerClaimReadinessRequirementsSQL row count = %d, want 27", reqRows)
	}
	if fmt.Sprint(domainSet) != fmt.Sprint(reqSet) {
		t.Fatalf("domain set mismatch between domains SQL (%v) and requirements SQL (%v)", domainSet, reqSet)
	}
	specSet := make(map[string]bool, len(pgshared.ReducerClaimReadinessSpecs))
	for _, spec := range pgshared.ReducerClaimReadinessSpecs {
		specSet[string(spec.Domain)] = true
	}
	if fmt.Sprint(specSet) != fmt.Sprint(domainSet) {
		t.Fatalf("spec domain set (%v) differs from rendered SQL (%v)", specSet, domainSet)
	}

	// Negative mutation checks prove validateReducerClaimReadinessSpecs catches every rule.
	t.Run("rejects_duplicate_domain", func(t *testing.T) {
		mutated := append(slices.Clone(pgshared.ReducerClaimReadinessSpecs), pgshared.ReducerClaimReadinessSpecs[0])
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("duplicate domain mutation passed validator")
		}
	})
	t.Run("rejects_zero_requirements", func(t *testing.T) {
		mutated := slices.Clone(pgshared.ReducerClaimReadinessSpecs)
		mutated[0].Requirements = nil
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("zero requirements mutation passed validator")
		}
	})
	t.Run("rejects_unknown_gate_class", func(t *testing.T) {
		mutated := slices.Clone(pgshared.ReducerClaimReadinessSpecs)
		mutated[0].GateClass = "unregistered_gate_class"
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("unknown gateClass mutation passed validator")
		}
	})
	t.Run("rejects_scope_prefix_without_prefix", func(t *testing.T) {
		mutated := []pgshared.ReducerClaimReadinessSpec{{
			Domain:               reducercontract.DomainEC2UsesProfileMaterialization,
			GateClass:            readinessGateClassEC2ScopePrefix,
			AcceptanceUnitSource: readinessAcceptanceScopePrefix,
			Requirements:         []pgshared.ReducerClaimReadinessRequirement{{Keyspace: gpphase.KeyspaceCloudResourceUID, Phase: gpphase.PhaseCanonicalNodesCommitted}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("scope_prefix with empty acceptanceUnitPrefix passed validator")
		}
	})
	t.Run("rejects_payload_entity_key_with_prefix", func(t *testing.T) {
		mutated := []pgshared.ReducerClaimReadinessSpec{{
			Domain:               reducercontract.DomainAWSRelationshipMaterialization,
			GateClass:            readinessGateClassCloudResourceUID,
			AcceptanceUnitSource: readinessAcceptancePayloadEntityKey,
			Requirements: []pgshared.ReducerClaimReadinessRequirement{{
				Keyspace:             gpphase.KeyspaceCloudResourceUID,
				Phase:                gpphase.PhaseCanonicalNodesCommitted,
				AcceptanceUnitPrefix: ec2InstanceNodeAcceptanceUnitPrefix,
			}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("payload_entity_key with non-empty acceptanceUnitPrefix passed validator")
		}
	})
	t.Run("rejects_unknown_acceptance_source", func(t *testing.T) {
		mutated := slices.Clone(pgshared.ReducerClaimReadinessSpecs)
		mutated[0].AcceptanceUnitSource = "unknown_source"
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("unknown acceptanceUnitSource passed validator")
		}
	})
	t.Run("rejects_unsafe_sql_literal_chars", func(t *testing.T) {
		mutated := []pgshared.ReducerClaimReadinessSpec{{
			Domain:               reducercontract.Domain("bad'domain"),
			GateClass:            readinessGateClassCloudResourceUID,
			AcceptanceUnitSource: readinessAcceptancePayloadEntityKey,
			Requirements: []pgshared.ReducerClaimReadinessRequirement{{
				Keyspace: gpphase.KeyspaceCloudResourceUID,
				Phase:    gpphase.PhaseCanonicalNodesCommitted,
			}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("single-quote domain mutation passed validator")
		}
	})
}
