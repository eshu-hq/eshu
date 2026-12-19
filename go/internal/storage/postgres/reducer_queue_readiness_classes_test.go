// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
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

func validateReducerClaimReadinessSpecs(specs []reducerClaimReadinessSpec) []string {
	validGateClasses := map[string]bool{
		readinessGateClassCloudResourceUID:          true,
		readinessGateClassKubernetesWorkloadUID:     true,
		readinessGateClassSecurityGroupReachability: true,
		readinessGateClassEC2ScopePrefix:            true,
	}
	var violations []string
	seen := make(map[reducercontract.Domain]bool, len(specs))
	for _, spec := range specs {
		if strings.TrimSpace(string(spec.domain)) == "" {
			violations = append(violations, "spec has empty domain")
			continue
		}
		if !isSafeReadinessSQLLiteral(string(spec.domain)) {
			violations = append(violations, fmt.Sprintf("domain %q contains disallowed SQL literal characters", spec.domain))
		}
		if seen[spec.domain] {
			violations = append(violations, fmt.Sprintf("duplicate domain %q", spec.domain))
		}
		seen[spec.domain] = true
		if len(spec.requirements) == 0 {
			violations = append(violations, fmt.Sprintf("domain %q has zero requirements", spec.domain))
		}
		if !validGateClasses[spec.gateClass] {
			violations = append(violations, fmt.Sprintf("domain %q has unknown gateClass %q", spec.domain, spec.gateClass))
		}
		if spec.acceptanceUnitSource != readinessAcceptancePayloadEntityKey &&
			spec.acceptanceUnitSource != readinessAcceptanceScopePrefix {
			violations = append(violations, fmt.Sprintf("domain %q has unknown acceptanceUnitSource %q", spec.domain, spec.acceptanceUnitSource))
		}
		for i, req := range spec.requirements {
			if strings.TrimSpace(string(req.keyspace)) == "" || strings.TrimSpace(string(req.phase)) == "" {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d has blank keyspace/phase", spec.domain, i))
			}
			if !isSafeReadinessSQLLiteral(string(req.keyspace)) || !isSafeReadinessSQLLiteral(string(req.phase)) {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d has disallowed SQL literal characters", spec.domain, i))
			}
			hasPrefix := req.acceptanceUnitPrefix != ""
			if hasPrefix && !isSafeReadinessSQLLiteral(req.acceptanceUnitPrefix) {
				violations = append(violations, fmt.Sprintf("domain %q requirement %d acceptanceUnitPrefix %q contains disallowed SQL literal characters", spec.domain, i, req.acceptanceUnitPrefix))
			}
			if spec.acceptanceUnitSource == readinessAcceptanceScopePrefix && !hasPrefix {
				violations = append(violations, fmt.Sprintf("domain %q scope_prefix requirement %d has empty acceptanceUnitPrefix", spec.domain, i))
			}
			if spec.acceptanceUnitSource == readinessAcceptancePayloadEntityKey && hasPrefix {
				violations = append(violations, fmt.Sprintf("domain %q payload_entity_key requirement %d has non-empty acceptanceUnitPrefix %q", spec.domain, i, req.acceptanceUnitPrefix))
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

	if violations := validateReducerClaimReadinessSpecs(reducerClaimReadinessSpecs); len(violations) != 0 {
		t.Fatalf("reducerClaimReadinessSpecs invariant violations:\n  %s", strings.Join(violations, "\n  "))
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
	specSet := make(map[string]bool, len(reducerClaimReadinessSpecs))
	for _, spec := range reducerClaimReadinessSpecs {
		specSet[string(spec.domain)] = true
	}
	if fmt.Sprint(specSet) != fmt.Sprint(domainSet) {
		t.Fatalf("spec domain set (%v) differs from rendered SQL (%v)", specSet, domainSet)
	}

	// Negative mutation checks prove validateReducerClaimReadinessSpecs catches every rule.
	t.Run("rejects_duplicate_domain", func(t *testing.T) {
		mutated := append(slices.Clone(reducerClaimReadinessSpecs), reducerClaimReadinessSpecs[0])
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("duplicate domain mutation passed validator")
		}
	})
	t.Run("rejects_zero_requirements", func(t *testing.T) {
		mutated := slices.Clone(reducerClaimReadinessSpecs)
		mutated[0].requirements = nil
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("zero requirements mutation passed validator")
		}
	})
	t.Run("rejects_unknown_gate_class", func(t *testing.T) {
		mutated := slices.Clone(reducerClaimReadinessSpecs)
		mutated[0].gateClass = "unregistered_gate_class"
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("unknown gateClass mutation passed validator")
		}
	})
	t.Run("rejects_scope_prefix_without_prefix", func(t *testing.T) {
		mutated := []reducerClaimReadinessSpec{{
			domain:               reducercontract.DomainEC2UsesProfileMaterialization,
			gateClass:            readinessGateClassEC2ScopePrefix,
			acceptanceUnitSource: readinessAcceptanceScopePrefix,
			requirements:         []reducerClaimReadinessRequirement{{keyspace: gpphase.KeyspaceCloudResourceUID, phase: gpphase.PhaseCanonicalNodesCommitted}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("scope_prefix with empty acceptanceUnitPrefix passed validator")
		}
	})
	t.Run("rejects_payload_entity_key_with_prefix", func(t *testing.T) {
		mutated := []reducerClaimReadinessSpec{{
			domain:               reducercontract.DomainAWSRelationshipMaterialization,
			gateClass:            readinessGateClassCloudResourceUID,
			acceptanceUnitSource: readinessAcceptancePayloadEntityKey,
			requirements: []reducerClaimReadinessRequirement{{
				keyspace:             gpphase.KeyspaceCloudResourceUID,
				phase:                gpphase.PhaseCanonicalNodesCommitted,
				acceptanceUnitPrefix: ec2InstanceNodeAcceptanceUnitPrefix,
			}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("payload_entity_key with non-empty acceptanceUnitPrefix passed validator")
		}
	})
	t.Run("rejects_unknown_acceptance_source", func(t *testing.T) {
		mutated := slices.Clone(reducerClaimReadinessSpecs)
		mutated[0].acceptanceUnitSource = "unknown_source"
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("unknown acceptanceUnitSource passed validator")
		}
	})
	t.Run("rejects_unsafe_sql_literal_chars", func(t *testing.T) {
		mutated := []reducerClaimReadinessSpec{{
			domain:               reducercontract.Domain("bad'domain"),
			gateClass:            readinessGateClassCloudResourceUID,
			acceptanceUnitSource: readinessAcceptancePayloadEntityKey,
			requirements: []reducerClaimReadinessRequirement{{
				keyspace: gpphase.KeyspaceCloudResourceUID,
				phase:    gpphase.PhaseCanonicalNodesCommitted,
			}},
		}}
		if v := validateReducerClaimReadinessSpecs(mutated); len(v) == 0 {
			t.Fatal("single-quote domain mutation passed validator")
		}
	})
}
