// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

func allCompiledReadinessGroupQueries() []compiledReadinessGroupQuery {
	return []compiledReadinessGroupQuery{
		readinessGroupQuerySourceHealth,
		readinessGroupQueryAdvisoryExploitability,
		readinessGroupQueryPackageConsumptionRegistry,
		readinessGroupQueryImageScanTierLegacy,
		readinessGroupQueryImageScanTierCurrent,
		readinessGroupQueryUnsupportedRepoPackage,
		readinessGroupQueryUnsupportedImageLegacy,
		readinessGroupQueryUnsupportedImageCurrent,
		readinessGroupQueryGovulncheckLegacy,
		readinessGroupQueryGovulncheckCurrent,
	}
}

func densePlaceholderForCanonical(q compiledReadinessGroupQuery, canonical int) (int, bool) {
	for i, idx := range q.argIndices {
		if idx == canonical {
			return i + 1, true
		}
	}
	return 0, false
}

func classifyReadinessGroupSQL(sqlText string) string {
	switch {
	case strings.Contains(sqlText, "invalid_vulnerability_source_targets"):
		return readinessGroupSourceHealth
	case strings.Contains(sqlText, "FROM vulnerability_advisory"):
		return readinessGroupAdvisoryExploitability
	case strings.Contains(sqlText, "package_manifest_dependency AS ("):
		return readinessGroupPackageConsumptionRegistry
	case strings.Contains(sqlText, "FROM scanner_worker_analysis"):
		return readinessGroupImageScanTier
	case strings.Contains(sqlText, "package_dependency_gap_active"):
		return readinessGroupUnsupportedRepoPackage
	case strings.Contains(sqlText, "sbom_warning_active"):
		return readinessGroupUnsupportedImage
	case strings.Contains(sqlText, "govulncheck_scanner_state_candidates"):
		return readinessGroupGovulncheckSourceState
	default:
		return "unknown"
	}
}

func assertReadinessExecutedGroups(t *testing.T, sqls []string, wantGroups []string, forbiddenSubstrings []string) {
	t.Helper()
	gotGroups := make([]string, len(sqls))
	for i, s := range sqls {
		gotGroups[i] = classifyReadinessGroupSQL(s)
		for _, forbidden := range forbiddenSubstrings {
			if strings.Contains(s, forbidden) {
				t.Errorf("group %d (%s) unexpectedly contains forbidden SQL %q", i, gotGroups[i], forbidden)
			}
		}
	}
	if !reflect.DeepEqual(gotGroups, wantGroups) {
		t.Errorf("executed readiness groups = %v, want %v", gotGroups, wantGroups)
	}
}

func TestCompileReadinessGroupQuerySinglePassAndLiteralSafe(t *testing.T) {
	t.Parallel()

	t.Run("monolith compiles to identity renumber", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			sql     string
			maxArgs int
			auth    bool
		}{
			{"legacy", ListReadinessQuery, readinessCanonicalBaseArgCount, false},
			{"current", listCurrentReadinessQuery, readinessCanonicalProtectedArgCount, true},
		} {
			compiled := compileReadinessGroupQuery(tc.name, tc.sql, tc.maxArgs, tc.auth)
			if compiled.sql != tc.sql {
				t.Fatalf("%s monolith renumber drifted from identity", tc.name)
			}
			wantIndices := make([]int, tc.maxArgs)
			for i := range wantIndices {
				wantIndices[i] = i + 1
			}
			if !reflect.DeepEqual(compiled.argIndices, wantIndices) {
				t.Fatalf("%s argIndices = %v, want 1..%d", tc.name, compiled.argIndices, tc.maxArgs)
			}
		}
	})

	t.Run("skips single-quoted literals and SQL comments without double renumbering", func(t *testing.T) {
		t.Parallel()
		raw := "SELECT '$11', '''$20''', $10, $2 -- ignore $9 and $25\n/* ignore $19 */\nWHERE a = $2 AND b = $10"
		compiled := compileReadinessGroupQuery("literal-test", raw, readinessCanonicalBaseArgCount, false)
		wantSQL := "SELECT '$11', '''$20''', $2, $1 -- ignore $9 and $25\n/* ignore $19 */\nWHERE a = $1 AND b = $2"
		if compiled.sql != wantSQL {
			t.Fatalf("compiled SQL =\n%s\nwant:\n%s", compiled.sql, wantSQL)
		}
		if !reflect.DeepEqual(compiled.argIndices, []int{2, 10}) {
			t.Fatalf("argIndices = %v, want [2 10]", compiled.argIndices)
		}
	})

	t.Run("all compiled group queries have dense placeholders matching argIndices", func(t *testing.T) {
		t.Parallel()
		placeholderRE := regexp.MustCompile(`\$([0-9]+)`)
		canonicalBase := readinessQueryArguments(ReadinessQuery{
			CVEID: "CVE-2026-13165", PackageID: "npm://registry.npmjs.org/lodash",
			RepositoryID: "repository:r1", SubjectDigest: "sha256:abc", ImageRef: "registry.example.invalid/app:1",
		}, readinessTarget{}, time.Now().UTC())
		canonicalProtected := append(append([]any(nil), canonicalBase...), supplyChainImpactCallerAuthorizationArgs(context.Background())...)

		for _, group := range allCompiledReadinessGroupQueries() {
			stripped := stripSQLLineComments(group.sql)
			seen := map[int]bool{}
			highest := 0
			for _, m := range placeholderRE.FindAllStringSubmatch(stripped, -1) {
				n, err := strconv.Atoi(m[1])
				if err != nil {
					t.Fatalf("%s: parse %q: %v", group.name, m[0], err)
				}
				seen[n] = true
				highest = max(highest, n)
			}
			if highest != len(group.argIndices) {
				t.Errorf("%s (auth=%t): highest placeholder = $%d, argIndices = %d", group.name, group.hasScannerAuth, highest, len(group.argIndices))
			}
			for i := 1; i <= highest; i++ {
				if !seen[i] {
					t.Errorf("%s (auth=%t): gap at placeholder $%d (argIndices=%v)", group.name, group.hasScannerAuth, i, group.argIndices)
				}
			}
			src := canonicalBase
			if group.hasScannerAuth {
				src = canonicalProtected
			}
			if bound := group.bind(src); len(bound) != len(group.argIndices) {
				t.Errorf("%s (auth=%t): bound len = %d, want %d", group.name, group.hasScannerAuth, len(bound), len(group.argIndices))
			}
		}
	})
}

func TestCompiledReadinessProtectedGroupScannerAuthContract(t *testing.T) {
	t.Parallel()

	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:               auth.AuthModeScoped,
		TenantID:           "tenant-13165",
		WorkspaceID:        "workspace-13165",
		SubjectClass:       "collector",
		PolicyRevisionHash: "policy-13165",
		AllowedScopeIDs:    []string{"scope-a", "scope-b"},
	})
	canonicalBase := readinessQueryArguments(ReadinessQuery{
		RepositoryID: "repository:r1", SubjectDigest: "sha256:abc", ImageRef: "registry.example.invalid/app:1",
	}, readinessTarget{}, time.Now().UTC())
	authArgs := supplyChainImpactCallerAuthorizationArgs(scopedCtx)
	canonicalProtected := append(append([]any(nil), canonicalBase...), authArgs...)

	// Group 1 (source_health) must have zero scanner_worker_warning_active and
	// zero currentScannerFactPredicate copies.
	for _, forbidden := range []string{"scanner_worker_warning_active", "eshu_security.role_policy_state", "scanner_image_scan_fact_associations"} {
		if strings.Contains(readinessGroupQuerySourceHealth.sql, forbidden) {
			t.Errorf("source_health group must not contain %q", forbidden)
		}
	}

	authGroupsSeen := 0
	for _, group := range allCompiledReadinessGroupQueries() {
		policyCount := strings.Count(group.sql, "eshu_security.role_policy_state")
		if !group.hasScannerAuth {
			if policyCount != 0 {
				t.Errorf("non-auth group %s unexpectedly carries %d scanner auth predicates", group.name, policyCount)
			}
			continue
		}
		authGroupsSeen++
		if policyCount != 1 {
			t.Errorf("protected group %s carries %d scanner auth predicates, want exactly 1", group.name, policyCount)
		}
		bound := group.bind(canonicalProtected)
		var dense [readinessScannerAuthArgCount]int
		for offset := range readinessScannerAuthArgCount {
			canonical := readinessScannerAuthFirstCanonical + offset
			pos, ok := densePlaceholderForCanonical(group, canonical)
			if !ok {
				t.Fatalf("protected group %s missing canonical auth arg $%d", group.name, canonical)
			}
			dense[offset] = pos
			if !reflect.DeepEqual(bound[pos-1], authArgs[offset]) {
				t.Errorf("protected group %s auth slot %d (canonical $%d -> dense $%d) bound %#v, want %#v",
					group.name, offset, canonical, pos, bound[pos-1], authArgs[offset])
			}
		}
		for _, wantFragment := range []string{
			fmt.Sprintf("NOT $%d::boolean OR fact.scope_id = ANY($%d::text[])", dense[0], dense[5]),
			fmt.Sprintf("target.tenant_id = $%d", dense[1]),
			fmt.Sprintf("target.workspace_id = $%d", dense[2]),
			fmt.Sprintf("target.subject_class = $%d", dense[3]),
			fmt.Sprintf("binding.policy_revision_hash = $%d", dense[4]),
			fmt.Sprintf("binding.source_scope_id = ANY($%d::text[])", dense[5]),
		} {
			if !strings.Contains(group.sql, wantFragment) {
				t.Errorf("protected group %s missing renumbered auth fragment %q", group.name, wantFragment)
			}
		}
		if strings.Contains(group.sql, fmt.Sprintf("$%d", len(group.argIndices)+1)) {
			t.Errorf("protected group %s references placeholder beyond dense count %d", group.name, len(group.argIndices))
		}
	}
	if authGroupsSeen != 3 {
		t.Fatalf("protected scanner auth groups = %d, want 3 (image_scan_tier, unsupported_image, govulncheck_source_state)", authGroupsSeen)
	}
}

func TestSelectReadinessGroupQueriesRawAnchorGating(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		query ReadinessQuery
		want  []string
	}{
		{
			name:  "CVE only",
			query: ReadinessQuery{CVEID: "CVE-2026-13165"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry},
		},
		{
			name:  "Package only",
			query: ReadinessQuery{PackageID: "npm://registry.npmjs.org/lodash"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupUnsupportedRepoPackage},
		},
		{
			name:  "Repository only",
			query: ReadinessQuery{RepositoryID: "repository:r1"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupUnsupportedRepoPackage, readinessGroupGovulncheckSourceState},
		},
		{
			name:  "SubjectDigest only",
			query: ReadinessQuery{SubjectDigest: "sha256:abc"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupImageScanTier, readinessGroupUnsupportedImage},
		},
		{
			name:  "ImageRef only",
			query: ReadinessQuery{ImageRef: "registry.example.invalid/app:1"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupImageScanTier, readinessGroupUnsupportedImage},
		},
		{
			name:  "SubjectDigest + ImageRef",
			query: ReadinessQuery{SubjectDigest: "sha256:abc", ImageRef: "registry.example.invalid/app:1"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupImageScanTier, readinessGroupUnsupportedImage},
		},
		{
			name:  "SubjectDigest + Repository",
			query: ReadinessQuery{SubjectDigest: "sha256:abc", RepositoryID: "repository:r1"},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupImageScanTier, readinessGroupUnsupportedRepoPackage, readinessGroupUnsupportedImage, readinessGroupGovulncheckSourceState},
		},
		{
			name:  "whitespace-only RepositoryID matches raw SQL $11 <> ''",
			query: ReadinessQuery{SubjectDigest: "sha256:abc", RepositoryID: " "},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupImageScanTier, readinessGroupUnsupportedRepoPackage, readinessGroupUnsupportedImage, readinessGroupGovulncheckSourceState},
		},
		{
			name:  "whitespace-only SubjectDigest matches raw SQL $12 <> ''",
			query: ReadinessQuery{CVEID: "CVE-2026-13165", SubjectDigest: " "},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupImageScanTier, readinessGroupUnsupportedImage},
		},
		{
			name:  "whitespace-only ImageRef matches raw SQL $14 <> ''",
			query: ReadinessQuery{CVEID: "CVE-2026-13165", ImageRef: " "},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupImageScanTier, readinessGroupUnsupportedImage},
		},
		{
			name:  "whitespace-only PackageID matches raw SQL $10 <> ''",
			query: ReadinessQuery{SubjectDigest: "sha256:abc", PackageID: " "},
			want:  []string{readinessGroupSourceHealth, readinessGroupAdvisoryExploitability, readinessGroupPackageConsumptionRegistry, readinessGroupImageScanTier, readinessGroupUnsupportedRepoPackage, readinessGroupUnsupportedImage},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, protected := range []bool{false, true} {
				groups := selectReadinessGroupQueries(tc.query, protected)
				got := make([]string, len(groups))
				for i, g := range groups {
					got[i] = g.name
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Errorf("protected=%t groups = %v, want %v", protected, got, tc.want)
				}
			}
		})
	}
}

func TestReadinessGroup1FailClosedShortCircuitAndPrecedence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, tc := range []struct {
		name      string
		rows      [][]any
		wantErr   error
		wantCause string
	}{
		{
			name: "malformed short-circuits before later groups",
			rows: [][]any{
				cov8ReadinessRow(sourceStateInvalidMarker, 0, nil, true, nil, nil, nil, nil),
				cov8ReadinessRow(sourceStateOverflowMarker, 0, nil, false, nil, nil, nil, nil),
			},
			wantErr:   ErrReadinessSourceTargetsMalformed,
			wantCause: ReadinessUnavailableCauseTargetsMalformed,
		},
		{
			name: "overflow short-circuits before later groups",
			rows: [][]any{
				cov8ReadinessRow(sourceStateInvalidMarker, 0, nil, false, nil, nil, nil, nil),
				cov8ReadinessRow(sourceStateOverflowMarker, 0, nil, true, nil, nil, nil, nil),
			},
			wantErr:   ErrReadinessSourceTargetsOverflow,
			wantCause: ReadinessUnavailableCauseTargetsOverflow,
		},
		{
			name: "malformed wins over overflow even when overflow row arrives first",
			rows: [][]any{
				cov8ReadinessRow(sourceStateOverflowMarker, 0, nil, true, nil, nil, nil, nil),
				cov8ReadinessRow(sourceStateInvalidMarker, 0, nil, true, nil, nil, nil, nil),
			},
			wantErr:   ErrReadinessSourceTargetsMalformed,
			wantCause: ReadinessUnavailableCauseTargetsMalformed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tx := &cov8ImpactTx{queryFunc: func(sqlText string) cov8ImpactStep {
				if strings.Contains(sqlText, "to_regclass") {
					return cov8AuthorityPresentStep()
				}
				if strings.Contains(sqlText, "invalid_vulnerability_source_targets") {
					return cov8ImpactStep{rows: tc.rows}
				}
				return cov8ImpactStep{err: errors.New("later group must not run after Group 1 fail-closed")}
			}}
			store := NewPostgresReadinessStoreWithReadStore(&cov8ImpactReadStore{tx: tx})
			_, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:r1"})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if got := ReadinessUnavailableCause(err); got != tc.wantCause {
				t.Errorf("cause = %q, want %q", got, tc.wantCause)
			}
			if tx.queries != 2 {
				t.Fatalf("tx.queries = %d, want 2 (authority probe + Group 1 only)", tx.queries)
			}
			assertReadinessExecutedGroups(t, tx.sqls[1:], []string{readinessGroupSourceHealth}, []string{
				"FROM vulnerability_advisory", "package_manifest_dependency AS (",
				"FROM unsupported_target", "govulncheck_scanner_state_candidates",
			})
		})
	}
}

func TestReadinessSpanTelemetryAttributes(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	tracer := tp.Tracer("readiness-test")

	t.Run("decomposed mode records mode and closed-set groups with no anchor leakage", func(t *testing.T) {
		ctx, span := tracer.Start(context.Background(), "decomposed")
		tx := &cov8ImpactTx{queryFunc: func(sqlText string) cov8ImpactStep {
			if strings.Contains(sqlText, "to_regclass") {
				return cov8AuthorityPresentStep()
			}
			return cov8ImpactStep{}
		}}
		store := NewPostgresReadinessStoreWithReadStore(&cov8ImpactReadStore{tx: tx})
		if _, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:secret-repo-13165"}); err != nil {
			t.Fatalf("ReadSupplyChainImpactReadiness: %v", err)
		}
		span.End()

		ended := recorder.Ended()
		last := ended[len(ended)-1]
		attrs := map[string]any{}
		for _, kv := range last.Attributes() {
			attrs[string(kv.Key)] = kv.Value.AsInterface()
			if strings.Contains(fmt.Sprint(kv.Value.AsInterface()), "secret-repo-13165") {
				t.Errorf("span attribute %q leaked anchor value: %v", kv.Key, kv.Value.AsInterface())
			}
		}
		if attrs[readinessModeSpanAttribute] != readinessModeDecomposed {
			t.Errorf("%s = %v, want %q", readinessModeSpanAttribute, attrs[readinessModeSpanAttribute], readinessModeDecomposed)
		}
		wantGroups := []string{
			readinessGroupSourceHealth, readinessGroupAdvisoryExploitability,
			readinessGroupPackageConsumptionRegistry, readinessGroupUnsupportedRepoPackage,
			readinessGroupGovulncheckSourceState,
		}
		if !reflect.DeepEqual(attrs[readinessGroupsSpanAttribute], wantGroups) {
			t.Errorf("%s = %v, want %v", readinessGroupsSpanAttribute, attrs[readinessGroupsSpanAttribute], wantGroups)
		}
	})

	t.Run("monolithic fallback records monolithic_fallback mode", func(t *testing.T) {
		ctx, span := tracer.Start(context.Background(), "fallback")
		store := NewPostgresReadinessStore(cov8NarrowReadinessDB{})
		_, _ = store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{RepositoryID: "repository:fallback-13165"})
		span.End()

		ended := recorder.Ended()
		last := ended[len(ended)-1]
		attrs := map[string]any{}
		for _, kv := range last.Attributes() {
			attrs[string(kv.Key)] = kv.Value.AsInterface()
		}
		if attrs[readinessModeSpanAttribute] != readinessModeMonolithicFallback {
			t.Errorf("%s = %v, want %q", readinessModeSpanAttribute, attrs[readinessModeSpanAttribute], readinessModeMonolithicFallback)
		}
	})
}
