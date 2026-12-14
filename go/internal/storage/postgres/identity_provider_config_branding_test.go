// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func newBrandingStore(t *testing.T) (*IdentitySubjectStore, *providerConfigFakeDB) {
	t.Helper()
	fake := newProviderConfigFakeDB()
	store := NewIdentitySubjectStore(fake)
	store.SetProviderSecretKeyring(testKeyring(t))
	return store, fake
}

func createBrandedOIDC(t *testing.T, store *IdentitySubjectStore, label, preset string) {
	t.Helper()
	if _, err := store.CreateProviderConfig(context.Background(), ProviderConfigCreate{
		ProviderConfigID:  "pc_brand",
		TenantID:          "default",
		ProviderKind:      "external_oidc",
		ProviderKeyHash:   "hash_brand",
		RevisionID:        "rev_1",
		ConfigurationHash: "cfg_hash",
		PlaintextSecret:   `{"client_secret":"s"}`,
		DisplayLabel:      label,
		BrandPreset:       preset,
		Now:               time.Now(),
	}); err != nil {
		t.Fatalf("CreateProviderConfig() error = %v", err)
	}
}

// TestProviderConfigBrandingRoundTripsThroughCreateAndReads proves the label
// and preset written at create time come back on both the single-row and the
// list read paths.
func TestProviderConfigBrandingRoundTripsThroughCreateAndReads(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Acme Okta", "okta")

	detail, found, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil || !found {
		t.Fatalf("GetProviderConfigDetail() = %+v, %v, %v", detail, found, err)
	}
	if detail.DisplayLabel != "Acme Okta" || detail.BrandPreset != "okta" {
		t.Fatalf("detail branding = %q/%q, want Acme Okta/okta", detail.DisplayLabel, detail.BrandPreset)
	}
	items, err := store.ListProviderConfigs(context.Background(), "default")
	if err != nil || len(items) != 1 {
		t.Fatalf("ListProviderConfigs() = %+v, %v", items, err)
	}
	if items[0].DisplayLabel != "Acme Okta" || items[0].BrandPreset != "okta" {
		t.Fatalf("list branding = %q/%q, want Acme Okta/okta", items[0].DisplayLabel, items[0].BrandPreset)
	}
}

// TestProviderConfigWithoutBrandingReadsEmpty proves a row created without
// branding reads back with empty (NULL) label and preset.
func TestProviderConfigWithoutBrandingReadsEmpty(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "", "")

	detail, _, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil {
		t.Fatalf("GetProviderConfigDetail() error = %v", err)
	}
	if detail.DisplayLabel != "" || detail.BrandPreset != "" {
		t.Fatalf("detail branding = %q/%q, want empty", detail.DisplayLabel, detail.BrandPreset)
	}
}

func updateBranding(t *testing.T, store *IdentitySubjectStore, label, preset *string) {
	t.Helper()
	if _, err := store.UpdateProviderConfig(context.Background(), ProviderConfigUpdate{
		ProviderConfigID:  "pc_brand",
		TenantID:          "default",
		ProviderKind:      "external_oidc",
		RevisionID:        "rev_2",
		ConfigurationHash: "cfg_hash_2",
		PlaintextSecret:   `{"client_secret":"s2"}`,
		DisplayLabel:      label,
		BrandPreset:       preset,
		Now:               time.Now(),
	}); err != nil {
		t.Fatalf("UpdateProviderConfig() error = %v", err)
	}
}

// TestUpdateProviderConfigBrandingKeepSetAndClear proves the three update
// outcomes: omitted (nil) keeps the stored value, a value replaces it, and an
// explicit empty string clears it. Each field is independent.
func TestUpdateProviderConfigBrandingKeepSetAndClear(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Acme Okta", "okta")

	read := func() (string, string) {
		detail, _, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
		if err != nil {
			t.Fatalf("GetProviderConfigDetail() error = %v", err)
		}
		return detail.DisplayLabel, detail.BrandPreset
	}

	updateBranding(t, store, nil, nil)
	if l, p := read(); l != "Acme Okta" || p != "okta" {
		t.Fatalf("after nil/nil update branding = %q/%q, want unchanged", l, p)
	}

	// Revision ids are unique per write; reuse the fake by bumping the id.
	update := func(rev string, label, preset *string) {
		if _, err := store.UpdateProviderConfig(context.Background(), ProviderConfigUpdate{
			ProviderConfigID: "pc_brand", TenantID: "default", ProviderKind: "external_oidc",
			RevisionID: rev, ConfigurationHash: "h", PlaintextSecret: `{"client_secret":"s"}`,
			DisplayLabel: label, BrandPreset: preset, Now: time.Now(),
		}); err != nil {
			t.Fatalf("UpdateProviderConfig() error = %v", err)
		}
	}
	update("rev_3", strPtr("Corp SSO"), nil)
	if l, p := read(); l != "Corp SSO" || p != "okta" {
		t.Fatalf("after label-only update branding = %q/%q, want Corp SSO/okta", l, p)
	}
	update("rev_4", nil, strPtr("oidc"))
	if l, p := read(); l != "Corp SSO" || p != "oidc" {
		t.Fatalf("after preset-only update branding = %q/%q, want Corp SSO/oidc", l, p)
	}
	update("rev_5", strPtr(""), strPtr(""))
	if l, p := read(); l != "" || p != "" {
		t.Fatalf("after clear update branding = %q/%q, want empty", l, p)
	}
}

// TestBrandingColumnsAreSelectedOnlyForPublicSafeReads pins the SQL shape: the
// pre-auth login list selects the two branding columns and nothing that
// identifies the IdP.
func TestBrandingColumnsAreSelectedOnlyForPublicSafeReads(t *testing.T) {
	t.Parallel()
	for _, col := range []string{"display_label", "brand_preset"} {
		if !strings.Contains(listActiveLoginProvidersQuery, col) {
			t.Errorf("listActiveLoginProvidersQuery does not select %s", col)
		}
	}
	for _, banned := range []string{"issuer_hash", "metadata_url_hash", "entity_id_hash", "client_id_hash", "credential_handle", "sealed_secret"} {
		if strings.Contains(listActiveLoginProvidersQuery, banned) {
			t.Errorf("listActiveLoginProvidersQuery selects %s", banned)
		}
	}
}

// selectColumnCount returns the number of top-level columns in a single
// SELECT ... FROM statement, ignoring commas nested inside parentheses
// (COALESCE(...), casts) so a column list can be compared to a rows.Scan
// destination count without a live database.
func selectColumnCount(t *testing.T, query string) int {
	t.Helper()
	upper := strings.ToUpper(query)
	start := strings.Index(upper, "SELECT")
	end := strings.Index(upper, "\nFROM")
	if start < 0 || end < 0 || end < start {
		t.Fatalf("query has no SELECT ... FROM shape: %q", query)
	}
	list := query[start+len("SELECT") : end]
	depth, count := 0, 1
	for _, r := range list {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				count++
			}
		}
	}
	return count
}

// TestProviderConfigSelectColumnCountsMatchScanDestinations pins the column
// count of every provider-config SELECT to the number of rows.Scan
// destinations in its reader. The fake database returns canned rows keyed by
// query, so it cannot notice a SELECT that drifts from its Scan; real Postgres
// fails the read with "expected N destination arguments" (#12774 review).
func TestProviderConfigSelectColumnCountsMatchScanDestinations(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		query string
		scan  int
	}{
		{"GetProviderConfigDetail", selectProviderConfigDetailQuery, 11},
		{"ListProviderConfigsPage", selectProviderConfigsQuery, 11},
		{"ListProviderConfigRevisions", selectProviderConfigRevisionsQuery, 6},
		{"GetProviderConfigConnectionTestMaterial", selectProviderConfigConnectionTestMaterialQuery, 4},
		{"ListActiveLoginProvidersPage", listActiveLoginProvidersQuery, 4},
	}
	for _, tc := range cases {
		if got := selectColumnCount(t, tc.query); got != tc.scan {
			t.Errorf("%s SELECT has %d columns, rows.Scan has %d destinations", tc.name, got, tc.scan)
		}
	}
}

// TestConnectionTestMaterialQueryOmitsBranding keeps the test-connection read
// to the four columns it scans: branding is irrelevant to the connection
// probe and must not widen the secret-bearing read.
func TestConnectionTestMaterialQueryOmitsBranding(t *testing.T) {
	t.Parallel()
	for _, col := range []string{"display_label", "brand_preset"} {
		if strings.Contains(selectProviderConfigConnectionTestMaterialQuery, col) {
			t.Errorf("selectProviderConfigConnectionTestMaterialQuery selects %s", col)
		}
	}
}

type brandingScanErrRows struct {
	called  bool
	scanErr error
}

func (r *brandingScanErrRows) Next() bool {
	if r.called {
		return false
	}
	r.called = true
	return true
}

func (r *brandingScanErrRows) Scan(...any) error { return r.scanErr }
func (r *brandingScanErrRows) Close() error      { return nil }
func (r *brandingScanErrRows) Err() error        { return nil }

type brandingScanErrDB struct {
	scanErr error
}

func (d *brandingScanErrDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (d *brandingScanErrDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &brandingScanErrRows{scanErr: d.scanErr}, nil
}

// TestListActiveLoginProvidersWrapsScanError ensures rows.Scan failures in
// ListActiveLoginProvidersPage return a wrapped error instead of swallowing
// malformed rows.
func TestListActiveLoginProvidersWrapsScanError(t *testing.T) {
	t.Parallel()
	scanErr := errors.New("login provider scan boom")
	store := NewIdentitySubjectStore(&brandingScanErrDB{scanErr: scanErr})
	if _, err := store.ListActiveLoginProvidersPage(context.Background(), "default", 10, 0); !errors.Is(err, scanErr) {
		t.Fatalf("ListActiveLoginProvidersPage() error = %v, want wrapped %v", err, scanErr)
	}
}

type brandingUpdateErrDB struct {
	*providerConfigFakeDB
	brandingErr error
	commitErr   error
	rolledBack  bool
}

type brandingUpdateErrTx struct {
	db.Transaction
	parent      *brandingUpdateErrDB
	brandingErr error
	commitErr   error
}

func (tx *brandingUpdateErrTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if query == setProviderConfigBrandingQuery && tx.brandingErr != nil {
		return nil, tx.brandingErr
	}
	return tx.Transaction.ExecContext(ctx, query, args...)
}

func (tx *brandingUpdateErrTx) Commit() error {
	if tx.commitErr != nil {
		return tx.commitErr
	}
	return tx.Transaction.Commit()
}

func (tx *brandingUpdateErrTx) Rollback() error {
	if tx.parent != nil {
		tx.parent.rolledBack = true
	}
	return tx.Transaction.Rollback()
}

func (d *brandingUpdateErrDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.providerConfigFakeDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &brandingUpdateErrTx{Transaction: tx, parent: d, brandingErr: d.brandingErr, commitErr: d.commitErr}, nil
}

// TestUpdateProviderConfigWrapsBrandingExecError ensures errors from
// setProviderConfigBrandingQuery inside UpdateProviderConfig are wrapped with %w.
func TestUpdateProviderConfigWrapsBrandingExecError(t *testing.T) {
	t.Parallel()
	fake := newProviderConfigFakeDB()
	brandingErr := errors.New("branding exec boom")
	store := NewIdentitySubjectStore(&brandingUpdateErrDB{
		providerConfigFakeDB: fake,
		brandingErr:          brandingErr,
	})
	store.SetProviderSecretKeyring(testKeyring(t))
	createBrandedOIDC(t, store, "Acme Okta", "okta")

	_, err := store.UpdateProviderConfig(context.Background(), ProviderConfigUpdate{
		ProviderConfigID:  "pc_brand",
		TenantID:          "default",
		ProviderKind:      "external_oidc",
		RevisionID:        "rev_err",
		ConfigurationHash: "cfg_hash_err",
		PlaintextSecret:   `{"client_secret":"s"}`,
		DisplayLabel:      strPtr("Corp SSO"),
		Now:               time.Now(),
	})
	if !errors.Is(err, brandingErr) {
		t.Fatalf("UpdateProviderConfig() error = %v, want wrapped %v", err, brandingErr)
	}
}

// TestUpdateProviderConfigBrandingChangesOnlyBranding proves the
// branding-only write repairs drift without a new revision or status
// change, and reports Changed=false when branding already matches.
func TestUpdateProviderConfigBrandingChangesOnlyBranding(t *testing.T) {
	t.Parallel()
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Label A", "okta")

	result, err := store.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default", DisplayLabel: "Label B", BrandPreset: "okta",
	})
	if err != nil || !result.Found || !result.Changed {
		t.Fatalf("UpdateProviderConfigBranding() = %+v, %v", result, err)
	}
	if result.RevisionID != "rev_1" || result.Status != "draft" {
		t.Fatalf("result = %+v, want rev_1/draft untouched", result)
	}
	detail, found, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil || !found || detail.DisplayLabel != "Label B" {
		t.Fatalf("detail = %+v, %v, %v", detail, found, err)
	}
	revisions, err := store.ListProviderConfigRevisions(context.Background(), "pc_brand", "default")
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revisions = %+v, %v, want still one revision", revisions, err)
	}

	result, err = store.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default", DisplayLabel: "Label B", BrandPreset: "okta",
	})
	if err != nil || !result.Found || result.Changed {
		t.Fatalf("unchanged UpdateProviderConfigBranding() = %+v, %v, want Changed=false", result, err)
	}
	result, err = store.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_missing", TenantID: "default", DisplayLabel: "X", BrandPreset: "okta",
	})
	if err != nil || result.Found {
		t.Fatalf("missing UpdateProviderConfigBranding() = %+v, %v, want Found=false", result, err)
	}
}

// TestUpdateProviderConfigBrandingValidationErrorsAndPresetOnly covers nil DB,
// blank identifiers, preset-only drift, exec error wrapping, and commit error
// wrapping on UpdateProviderConfigBranding.
func TestUpdateProviderConfigBrandingValidationErrorsAndPresetOnly(t *testing.T) {
	t.Parallel()
	if _, err := NewIdentitySubjectStore(nil).UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default",
	}); err == nil {
		t.Fatal("nil db UpdateProviderConfigBranding() error = nil, want error")
	}
	store, _ := newBrandingStore(t)
	createBrandedOIDC(t, store, "Label A", "okta")
	for name, in := range map[string]ProviderConfigBrandingUpdate{
		"blank provider id": {ProviderConfigID: " ", TenantID: "default"},
		"blank tenant id":   {ProviderConfigID: "pc_brand", TenantID: " "},
	} {
		if _, err := store.UpdateProviderConfigBranding(context.Background(), in); err == nil {
			t.Fatalf("%s: UpdateProviderConfigBranding() error = nil, want error", name)
		}
	}
	presetRes, err := store.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default", DisplayLabel: "Label A", BrandPreset: "oidc",
	})
	if err != nil || !presetRes.Found || !presetRes.Changed {
		t.Fatalf("preset-only UpdateProviderConfigBranding() = %+v, %v, want Changed=true", presetRes, err)
	}
	detail, found, err := store.GetProviderConfigDetail(context.Background(), "pc_brand", "default")
	if err != nil || !found || detail.DisplayLabel != "Label A" || detail.BrandPreset != "oidc" {
		t.Fatalf("after preset-only update detail = %+v, %v, %v, want Label A/oidc", detail, found, err)
	}

	execErr := errors.New("branding-only exec boom")
	errDB := &brandingUpdateErrDB{
		providerConfigFakeDB: newProviderConfigFakeDB(),
		brandingErr:          execErr,
	}
	errStore := NewIdentitySubjectStore(errDB)
	errStore.SetProviderSecretKeyring(testKeyring(t))
	createBrandedOIDC(t, errStore, "Label A", "okta")
	errDB.rolledBack = false
	if _, err := errStore.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default", DisplayLabel: "Label B", BrandPreset: "okta",
	}); !errors.Is(err, execErr) {
		t.Fatalf("exec error = %v, want wrapped %v", err, execErr)
	}
	if !errDB.rolledBack {
		t.Fatal("failed UpdateProviderConfigBranding() did not roll back transaction")
	}

	commitErr := errors.New("branding-only commit boom")
	seedFake := newProviderConfigFakeDB()
	seedStore := NewIdentitySubjectStore(seedFake)
	seedStore.SetProviderSecretKeyring(testKeyring(t))
	createBrandedOIDC(t, seedStore, "Label A", "okta")
	commitStore := NewIdentitySubjectStore(&brandingUpdateErrDB{
		providerConfigFakeDB: seedFake,
		commitErr:            commitErr,
	})
	commitStore.SetProviderSecretKeyring(testKeyring(t))
	if _, err := commitStore.UpdateProviderConfigBranding(context.Background(), ProviderConfigBrandingUpdate{
		ProviderConfigID: "pc_brand", TenantID: "default", DisplayLabel: "Label B", BrandPreset: "okta",
	}); !errors.Is(err, commitErr) {
		t.Fatalf("commit error = %v, want wrapped %v", err, commitErr)
	}
}
