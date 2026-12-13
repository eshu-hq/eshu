// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"slices"
	"testing"
	"time"

	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	storagereadmodel "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

func verifyScanningAlertsTenantIsolationLive(
	ctx context.Context,
	t *testing.T,
	writerStore *storagereadmodel.Store,
	readStore *supplyreadmodel.PostgresStore,
	now time.Time,
) {
	t.Helper()
	f := storagereadmodel.Fence{Token: 1, ObservedAt: now}
	if _, err := writerStore.UpsertScanningAlerts(ctx, storagereadmodel.ScanningAlertWrite{
		ScopeID:      "scope:a",
		GenerationID: "gen-a-1",
		Alerts: []storagereadmodel.ScanningAlert{
			{
				Fence: f, AlertKind: storagereadmodel.AlertKindCodeScanning, Provider: "github",
				RepositoryID: "repository:r_a", AlertKey: "code-a-1",
				State: "open", Severity: "high", RuleID: "go/sqli", ProviderUpdatedAt: &now,
			},
			{
				Fence: f, AlertKind: storagereadmodel.AlertKindSecretScanning, Provider: "github",
				RepositoryID: "repository:r_a", AlertKey: "sec-a-1",
				State: "open", SecretType: "aws_access_key_id", Validity: "active", ProviderUpdatedAt: &now,
			},
		},
	}); err != nil {
		t.Fatalf("seed scope:a scanning alerts: %v", err)
	}
	if _, err := writerStore.UpsertScanningAlerts(ctx, storagereadmodel.ScanningAlertWrite{
		ScopeID:      "scope:b",
		GenerationID: "gen-b-1",
		Alerts: []storagereadmodel.ScanningAlert{
			{
				Fence: f, AlertKind: storagereadmodel.AlertKindCodeScanning, Provider: "github",
				RepositoryID: "repository:r_b", AlertKey: "code-b-1",
				State: "open", Severity: "critical", RuleID: "go/xss", ProviderUpdatedAt: &now,
			},
			{
				Fence: f, AlertKind: storagereadmodel.AlertKindSecretScanning, Provider: "github",
				RepositoryID: "repository:r_b", AlertKey: "sec-b-1",
				State: "open", SecretType: "github_pat", Validity: "active", ProviderUpdatedAt: &now,
			},
		},
	}); err != nil {
		t.Fatalf("seed scope:b scanning alerts: %v", err)
	}

	cases := []struct {
		name       string
		grant      supplyreadmodel.Grant
		wantCode   []string
		wantSecret []string
	}{
		{
			name:       "repo_only_r_a",
			grant:      supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
			wantCode:   []string{"code-a-1"},
			wantSecret: []string{"sec-a-1"},
		},
		{
			name:       "scope_only_scope_b",
			grant:      supplyreadmodel.Grant{AllowedScopeIDs: []string{"scope:b"}},
			wantCode:   []string{"code-b-1"},
			wantSecret: []string{"sec-b-1"},
		},
		{
			name: "both_arms_or_scope_a_and_repo_r_b",
			grant: supplyreadmodel.Grant{
				AllowedScopeIDs:      []string{"scope:a"},
				AllowedRepositoryIDs: []string{"repository:r_b"},
			},
			wantCode:   []string{"code-a-1", "code-b-1"},
			wantSecret: []string{"sec-a-1", "sec-b-1"},
		},
		{
			name:       "foreign_repo_grant",
			grant:      supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_foreign"}},
			wantCode:   []string{},
			wantSecret: []string{},
		},
	}

	for _, tc := range cases {
		codeRows, err := readStore.ListCodeScanningAlerts(ctx, supplyreadmodel.ScanningAlertFilter{
			Grant: tc.grant,
			Limit: 10,
		})
		if err != nil {
			t.Fatalf("ListCodeScanningAlerts(%s): %v", tc.name, err)
		}
		gotCode := make([]string, 0, len(codeRows))
		for _, r := range codeRows {
			gotCode = append(gotCode, r.AlertKey)
		}
		slices.Sort(gotCode)
		if !slices.Equal(gotCode, tc.wantCode) {
			t.Fatalf("ListCodeScanningAlerts(%s) keys = %v, want %v", tc.name, gotCode, tc.wantCode)
		}

		secretRows, err := readStore.ListSecretScanningAlerts(ctx, supplyreadmodel.ScanningAlertFilter{
			Grant: tc.grant,
			Limit: 10,
		})
		if err != nil {
			t.Fatalf("ListSecretScanningAlerts(%s): %v", tc.name, err)
		}
		gotSecret := make([]string, 0, len(secretRows))
		for _, r := range secretRows {
			gotSecret = append(gotSecret, r.AlertKey)
		}
		slices.Sort(gotSecret)
		if !slices.Equal(gotSecret, tc.wantSecret) {
			t.Fatalf("ListSecretScanningAlerts(%s) keys = %v, want %v", tc.name, gotSecret, tc.wantSecret)
		}
	}
}

func sbomComponentKeys(rows []supplyreadmodel.SBOMComponentRow) []string {
	keys := make([]string, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, r.ComponentKey)
	}
	slices.Sort(keys)
	return keys
}
