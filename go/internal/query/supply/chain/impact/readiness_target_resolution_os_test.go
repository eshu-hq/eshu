// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestResolveReadinessOSPackageRowsIdentityMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		rows    []readinessOSPackageRow
		wantIDs map[string][]packageidentity.ConsumptionKey
	}{
		{
			name: "deb purl with source package emits two distinct target packages",
			rows: []readinessOSPackageRow{{
				name:                 "libssl3",
				sourcePackage:        "openssl",
				purl:                 "pkg:deb/debian/libssl3@3.0.11-1~deb12u2?arch=amd64",
				distro:               "debian",
				vendorAdvisorySource: "debian",
			}},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://debian/libssl3": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "libssl3"}},
				"os://debian/openssl": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl"}},
			},
		},
		{
			name: "apk purl derives alpine OS identity",
			rows: []readinessOSPackageRow{{
				name:                 "openssl",
				sourcePackage:        "openssl",
				purl:                 "pkg:apk/alpine/openssl@3.1.4-r5?arch=x86_64",
				distro:               "alpine",
				vendorAdvisorySource: "alpine",
			}},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://alpine/openssl": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl"}},
			},
		},
		{
			name: "rpm almalinux and rocky purls preserve packageidentity namespace for binary and source",
			rows: []readinessOSPackageRow{
				{
					name:                 "openssl-libs",
					sourcePackage:        "openssl",
					purl:                 "pkg:rpm/almalinux/openssl-libs@3.0.7-18.el9_2?arch=x86_64",
					distro:               "almalinux",
					vendorAdvisorySource: "alma",
				},
				{
					name:                 "curl",
					purl:                 "pkg:rpm/rocky/curl@7.76.1-26.el9?arch=x86_64",
					distro:               "rocky",
					vendorAdvisorySource: "rocky",
				},
			},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://almalinux/openssl-libs": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl-libs"}},
				"os://almalinux/openssl":      {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl"}},
				"os://rocky/curl":             {{Ecosystem: packageidentity.EcosystemOS, PackageName: "curl"}},
			},
		},
		{
			name: "no-purl fallback prefers vendor_advisory_source over distro and lower-cases ASCII",
			rows: []readinessOSPackageRow{
				{
					name:                 "OpenSSL",
					distro:               "almalinux",
					vendorAdvisorySource: "Alma",
				},
				{
					name:   "Curl",
					distro: "Ubuntu",
				},
			},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://alma/openssl": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl"}},
				"os://ubuntu/curl":  {{Ecosystem: packageidentity.EcosystemOS, PackageName: "curl"}},
			},
		},
		{
			name: "namespace-less os purl never emits os://os and falls back to vendor",
			rows: []readinessOSPackageRow{
				{
					name:                 "curl",
					purl:                 "pkg:deb/curl@7.88.1-10",
					distro:               "debian",
					vendorAdvisorySource: "debian",
				},
				{
					name: "orphan-no-vendor",
					purl: "pkg:deb/orphan-no-vendor@1.0",
				},
			},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://debian/curl": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "curl"}},
			},
		},
		{
			name: "invalid source_package values are excluded while binary package survives",
			rows: []readinessOSPackageRow{
				{name: "pkg-slash", sourcePackage: "a/b", distro: "debian"},
				{name: "pkg-at", sourcePackage: "openssl@3", distro: "debian"},
				{name: "pkg-query", sourcePackage: "openssl?arch=src", distro: "debian"},
				{name: "pkg-hash", sourcePackage: "openssl#sub", distro: "debian"},
				{name: "pkg-space", sourcePackage: "open ssl", distro: "debian"},
				{name: "pkg-nbsp", sourcePackage: "open\u00a0ssl", distro: "debian"},
				{name: "pkg-blank", sourcePackage: "   ", distro: "debian"},
			},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://debian/pkg-slash": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-slash"}},
				"os://debian/pkg-at":    {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-at"}},
				"os://debian/pkg-query": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-query"}},
				"os://debian/pkg-hash":  {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-hash"}},
				"os://debian/pkg-space": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-space"}},
				"os://debian/pkg-nbsp":  {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-nbsp"}},
				"os://debian/pkg-blank": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "pkg-blank"}},
			},
		},
		{
			name: "empty vendor with absent or unparseable purl is skipped cleanly",
			rows: []readinessOSPackageRow{
				{name: "no-vendor-no-purl"},
				{name: "no-vendor-bad-purl", purl: "not-a-purl"},
				{name: "no-vendor-unsupported-purl", purl: "pkg:unknown/foo@1.0"},
				{name: "", distro: "debian"},
				{name: "valid-after-skips", purl: "not-a-purl", distro: "debian"},
			},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://debian/valid-after-skips": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "valid-after-skips"}},
			},
		},
		{
			name: "purl-only row with source_package infers vendor from canonical binary package ID",
			rows: []readinessOSPackageRow{{
				name:          "libssl3",
				sourcePackage: "openssl",
				purl:          "pkg:deb/debian/libssl3@3.0.11-1~deb12u2",
			}},
			wantIDs: map[string][]packageidentity.ConsumptionKey{
				"os://debian/libssl3": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "libssl3"}},
				"os://debian/openssl": {{Ecosystem: packageidentity.EcosystemOS, PackageName: "openssl"}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := resolveReadinessOSPackageRows(tc.rows)
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("resolveReadinessOSPackageRows() returned %d packages (%v), want %d (%v)", len(got), sortedPackageKeys(got), len(tc.wantIDs), tc.wantIDs)
			}
			for wantID, wantKeys := range tc.wantIDs {
				entry, ok := got[wantID]
				if !ok {
					t.Fatalf("missing expected package ID %q in %v", wantID, sortedPackageKeys(got))
				}
				if entry.packageID != wantID {
					t.Errorf("entry.packageID = %q, want %q", entry.packageID, wantID)
				}
				var gotKeys []packageidentity.ConsumptionKey
				for _, k := range entry.keys {
					if k.packageID != wantID {
						t.Errorf("key.packageID = %q, want %q", k.packageID, wantID)
					}
					if !k.parserTrusted {
						t.Errorf("key %+v has parserTrusted = false, want true", k)
					}
					gotKeys = append(gotKeys, k.key)
				}
				if !reflect.DeepEqual(gotKeys, wantKeys) {
					t.Errorf("keys for %q = %#v, want %#v", wantID, gotKeys, wantKeys)
				}
			}
		})
	}
}

func TestResolveReadinessTargetImageOSPackageUnionAndIntersect(t *testing.T) {
	t.Parallel()

	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

	t.Run("sbom_only", func(t *testing.T) {
		t.Parallel()
		queryer := &fakeReadinessTargetQueryer{
			sbomRows: [][]any{{"", "pkg:npm/lodash@4.17.21", "npm", "lodash"}},
		}
		got, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{SubjectDigest: digest}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(): %v", err)
		}
		if want := []string{"npm://registry.npmjs.org/lodash"}; !reflect.DeepEqual(got.PackageIDs, want) {
			t.Fatalf("PackageIDs = %v, want %v", got.PackageIDs, want)
		}
	})

	t.Run("scan_only", func(t *testing.T) {
		t.Parallel()
		queryer := &fakeReadinessTargetQueryer{
			osRows: [][]any{{"libssl3", "openssl", "pkg:deb/debian/libssl3@3.0.11", "debian", "debian"}},
		}
		got, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{SubjectDigest: digest}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(): %v", err)
		}
		want := []string{"os://debian/libssl3", "os://debian/openssl"}
		if !reflect.DeepEqual(got.PackageIDs, want) {
			t.Fatalf("PackageIDs = %v, want %v", got.PackageIDs, want)
		}
	})

	t.Run("sbom_plus_scan_union", func(t *testing.T) {
		t.Parallel()
		queryer := &fakeReadinessTargetQueryer{
			sbomRows: [][]any{
				{"", "pkg:npm/lodash@4.17.21", "npm", "lodash"},
				{"", "pkg:deb/debian/curl@7.88.1", "os", "curl"},
			},
			osRows: [][]any{
				{"curl", "curl", "pkg:deb/debian/curl@7.88.1", "debian", "debian"},
				{"libssl3", "openssl", "pkg:deb/debian/libssl3@3.0.11", "debian", "debian"},
			},
		}
		got, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{SubjectDigest: digest}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(): %v", err)
		}
		want := []string{
			"npm://registry.npmjs.org/lodash",
			"os://debian/curl",
			"os://debian/libssl3",
			"os://debian/openssl",
		}
		if !reflect.DeepEqual(got.PackageIDs, want) {
			t.Fatalf("PackageIDs = %v, want %v", got.PackageIDs, want)
		}
	})

	t.Run("package_id_intersects_image_union", func(t *testing.T) {
		t.Parallel()
		queryer := &fakeReadinessTargetQueryer{
			registryRows: [][]any{{"os://debian/openssl", "os", "openssl", "openssl", ""}},
			sbomRows:     [][]any{{"", "pkg:npm/lodash@4.17.21", "npm", "lodash"}},
			osRows:       [][]any{{"libssl3", "openssl", "pkg:deb/debian/libssl3@3.0.11", "debian", "debian"}},
		}
		got, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{
			PackageID:     "os://debian/openssl",
			SubjectDigest: digest,
		}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(matching package_id): %v", err)
		}
		if want := []string{"os://debian/openssl"}; !reflect.DeepEqual(got.PackageIDs, want) {
			t.Fatalf("PackageIDs = %v, want %v", got.PackageIDs, want)
		}

		miss, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{
			PackageID:     "npm://registry.npmjs.org/left-pad",
			SubjectDigest: digest,
		}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(non-matching package_id): %v", err)
		}
		if len(miss.PackageIDs) != 0 {
			t.Fatalf("non-matching package_id PackageIDs = %v, want empty", miss.PackageIDs)
		}
	})

	t.Run("cve_id_intersects_image_union", func(t *testing.T) {
		t.Parallel()
		queryer := &fakeReadinessTargetQueryer{
			cveRows: [][]any{
				{"os://debian/openssl", "pkg:deb/debian/openssl?arch=source", "os", "openssl"},
				{"npm://registry.npmjs.org/left-pad", "pkg:npm/left-pad@1.0.0", "npm", "left-pad"},
			},
			osRows: [][]any{{"libssl3", "openssl", "pkg:deb/debian/libssl3@3.0.11", "debian", "debian"}},
		}
		got, err := resolveReadinessTarget(context.Background(), queryer, ReadinessQuery{
			CVEID:         "CVE-2026-13075",
			SubjectDigest: digest,
		}, false)
		if err != nil {
			t.Fatalf("resolveReadinessTarget(cve + image): %v", err)
		}
		if want := []string{"os://debian/openssl"}; !reflect.DeepEqual(got.PackageIDs, want) {
			t.Fatalf("PackageIDs = %v, want %v", got.PackageIDs, want)
		}
	})
}

func TestResolveReadinessTargetNonImageReadsIssueZeroOSPackageQueries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		query ReadinessQuery
	}{
		{name: "cve_only", query: ReadinessQuery{CVEID: "CVE-2026-13075"}},
		{name: "package_only", query: ReadinessQuery{PackageID: "npm://registry.npmjs.org/lodash"}},
		{name: "cve_and_package", query: ReadinessQuery{CVEID: "CVE-2026-13075", PackageID: "npm://registry.npmjs.org/lodash"}},
		{name: "cve_and_repository", query: ReadinessQuery{CVEID: "CVE-2026-13075", RepositoryID: "repository:r_1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			queryer := &fakeReadinessTargetQueryer{
				cveRows: [][]any{{"npm://registry.npmjs.org/lodash", "pkg:npm/lodash@4.17.21", "npm", "lodash"}},
			}
			if _, err := resolveReadinessTarget(context.Background(), queryer, tc.query, true); err != nil {
				t.Fatalf("resolveReadinessTarget(): %v", err)
			}
			if queryer.osQueries != 0 {
				t.Fatalf("non-image query %s issued %d OS-package queries, want 0", tc.name, queryer.osQueries)
			}
			for _, seen := range queryer.seenSQL {
				if strings.Contains(seen, "vulnerability.os_package") || strings.Contains(seen, "scanner_worker.analysis") {
					t.Fatalf("non-image query %s executed scan-tier SQL: %.120s", tc.name, seen)
				}
			}
		})
	}
}

func TestReadinessOSPackageTargetSQLAuthorizationAndPlaceholders(t *testing.T) {
	t.Parallel()

	placeholderRE := regexp.MustCompile(`\$([0-9]+)`)
	collectPlaceholders := func(sqlText string) []int {
		seen := make(map[int]struct{})
		for _, match := range placeholderRE.FindAllStringSubmatch(sqlText, -1) {
			n, err := strconv.Atoi(match[1])
			if err != nil {
				t.Fatalf("parse placeholder %q: %v", match[0], err)
			}
			seen[n] = struct{}{}
		}
		out := make([]int, 0, len(seen))
		for n := range seen {
			out = append(out, n)
		}
		sort.Ints(out)
		return out
	}

	if got, want := collectPlaceholders(currentScannerFactPredicate), []int{26, 27, 28, 29, 30, 31}; !reflect.DeepEqual(got, want) {
		t.Fatalf("currentScannerFactPredicate placeholders = %v, want %v", got, want)
	}

	renumbered := renumberCurrentScannerFactPredicate(currentScannerFactPredicate, 4)
	if got, want := collectPlaceholders(renumbered), []int{4, 5, 6, 7, 8, 9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("renumbered predicate placeholders = %v, want %v", got, want)
	}
	roundTrip := strings.NewReplacer(
		"$4", "$26",
		"$5", "$27",
		"$6", "$28",
		"$7", "$29",
		"$8", "$30",
		"$9", "$31",
	).Replace(renumbered)
	if roundTrip != currentScannerFactPredicate {
		t.Fatalf("renumbered predicate did not round-trip byte-identically to currentScannerFactPredicate")
	}

	// Protected OS query splices currentScannerFactPredicate onto scanner_worker_analysis_in_scope only.
	if got := strings.Count(readinessCurrentDigestOSPackageTargetQuery, renumbered); got != 1 {
		t.Fatalf("protected OS query predicate occurrences = %d, want 1", got)
	}
	osActiveIdx := strings.Index(readinessCurrentDigestOSPackageTargetQuery, "os_package_active AS (")
	analysisIdx := strings.Index(readinessCurrentDigestOSPackageTargetQuery, "scanner_worker_analysis_in_scope AS (")
	predIdx := strings.Index(readinessCurrentDigestOSPackageTargetQuery, renumbered)
	if osActiveIdx < 0 || analysisIdx < 0 || predIdx < analysisIdx {
		t.Fatalf("predicate must sit inside scanner_worker_analysis_in_scope (os=%d analysis=%d pred=%d)", osActiveIdx, analysisIdx, predIdx)
	}
	if got, want := collectPlaceholders(readinessCurrentDigestOSPackageTargetQuery), []int{1, 2, 3, 4, 5, 6, 7, 8, 9}; !reflect.DeepEqual(got, want) {
		t.Fatalf("protected OS query placeholders = %v, want %v", got, want)
	}

	// Legacy OS query omits the predicate and binds $1..$3 only.
	if strings.Contains(readinessDigestOSPackageTargetQuery, "scanner_image_scan_fact_associations") {
		t.Fatalf("legacy OS query must not contain scanner_image_scan_fact_associations")
	}
	if got, want := collectPlaceholders(readinessDigestOSPackageTargetQuery), []int{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy OS query placeholders = %v, want %v", got, want)
	}

	// Statement/arg builder aligns argument count with placeholders for both protected and legacy variants.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t", WorkspaceID: "w",
		SubjectClass: "collector", PolicyRevisionHash: "p", AllowedScopeIDs: []string{"s"},
	})
	stmtLegacy, argsLegacy := readinessImageOSPackageTargetStatement(scopedCtx, ReadinessQuery{SubjectDigest: "sha256:aaa"}, []string{"sha256:aaa"}, false)
	if stmtLegacy != readinessDigestOSPackageTargetQuery || len(argsLegacy) != 3 {
		t.Fatalf("legacy statement/args mismatch: len(args)=%d, want 3", len(argsLegacy))
	}
	stmtProtected, argsProtected := readinessImageOSPackageTargetStatement(scopedCtx, ReadinessQuery{SubjectDigest: "sha256:aaa"}, []string{"sha256:aaa"}, true)
	if stmtProtected != readinessCurrentDigestOSPackageTargetQuery || len(argsProtected) != 9 {
		t.Fatalf("protected statement/args mismatch: len(args)=%d, want 9", len(argsProtected))
	}
}

func sortedPackageKeys(m map[string]readinessTargetPackage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

type fakeReadinessTargetQueryer struct {
	cveRows      [][]any
	sbomRows     [][]any
	osRows       [][]any
	registryRows [][]any
	digestRows   [][]any
	osQueries    int
	seenSQL      []string
}

func (f *fakeReadinessTargetQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.seenSQL = append(f.seenSQL, query)
	switch query {
	case readinessAffectedPackageTargetQuery:
		return &fakeReadinessRows{rows: f.cveRows}, nil
	case readinessDigestComponentTargetQuery:
		return &fakeReadinessRows{rows: f.sbomRows}, nil
	case readinessDigestOSPackageTargetQuery, readinessCurrentDigestOSPackageTargetQuery:
		f.osQueries++
		return &fakeReadinessRows{rows: f.osRows}, nil
	case readinessPackageRegistryTargetQuery:
		return &fakeReadinessRows{rows: f.registryRows}, nil
	case readinessImageRefDigestTargetQuery:
		return &fakeReadinessRows{rows: f.digestRows}, nil
	default:
		return nil, fmt.Errorf("unexpected SQL query in fakeReadinessTargetQueryer: %.80s", query)
	}
}

type fakeReadinessRows struct {
	rows  [][]any
	index int
}

func (r *fakeReadinessRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}

func (r *fakeReadinessRows) Scan(dest ...any) error {
	row := r.rows[r.index-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan column count mismatch: dest=%d row=%d", len(dest), len(row))
	}
	for i := range row {
		ptr, ok := dest[i].(*string)
		if !ok {
			return fmt.Errorf("unexpected scan destination type %T at column %d", dest[i], i)
		}
		val, ok := row[i].(string)
		if !ok {
			return fmt.Errorf("unexpected row value type %T at column %d", row[i], i)
		}
		*ptr = val
	}
	return nil
}

func (r *fakeReadinessRows) Err() error   { return nil }
func (r *fakeReadinessRows) Close() error { return nil }
