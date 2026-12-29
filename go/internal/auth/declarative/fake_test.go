// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// fakeStore is an in-memory Store that mirrors the real store's observable
// contracts the reconciler depends on: create lands in draft with the given
// revision active, update/revert reset status to draft, and enable requires
// the expected revision to still be active.
type fakeStore struct {
	details   map[string]pgstatus.ProviderConfigDetail
	revisions map[string][]string
	mappings  []pgstatus.AdminIdPGroupMappingListItem
	roles     map[string]bool

	creates        int
	updates        int
	reverts        int
	enables        int
	ensures        int
	brandingWrites int
	mapAdds        int
	mapCreateCalls int
	mapDels        int
	failNext       error

	// disables counts DisableProviderConfig calls that found a row, and
	// disableReqs records every request in call order. failDisable is a
	// one-shot error returned only by DisableProviderConfig, and
	// disableVanishes makes it report Found=false (a concurrent tombstone
	// between the reconciler's read and its disable write).
	disables        int
	disableReqs     []pgstatus.ProviderConfigDisable
	failDisable     error
	disableVanishes bool
}

// newFakeStore returns an empty fake where the admin and viewer catalog
// roles are active.
func newFakeStore() *fakeStore {
	return &fakeStore{
		details:   map[string]pgstatus.ProviderConfigDetail{},
		revisions: map[string][]string{},
		roles:     map[string]bool{"admin": true, "viewer": true},
	}
}

// key builds the tenant-scoped map key for one provider.
func key(tenantID, providerConfigID string) string {
	return tenantID + "/" + providerConfigID
}

// injected returns and clears a one-shot injected failure.
func (f *fakeStore) injected() error {
	err := f.failNext
	f.failNext = nil
	return err
}

func (f *fakeStore) EnsureTenantCatalogForDeclarativeProviders(_ context.Context, _, _, _ string, _ time.Time) error {
	if err := f.injected(); err != nil {
		return err
	}
	f.ensures++
	return nil
}

func (f *fakeStore) UpdateProviderConfigBranding(_ context.Context, b pgstatus.ProviderConfigBrandingUpdate) (pgstatus.ProviderConfigWriteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	k := key(b.TenantID, b.ProviderConfigID)
	d, ok := f.details[k]
	if !ok {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	changed := d.DisplayLabel != b.DisplayLabel || d.BrandPreset != b.BrandPreset
	if changed {
		f.brandingWrites++
		d.DisplayLabel = b.DisplayLabel
		d.BrandPreset = b.BrandPreset
		f.details[k] = d
	}
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: b.ProviderConfigID, RevisionID: d.ActiveRevisionID, Status: d.Status, Found: true, Changed: changed}, nil
}

func (f *fakeStore) GetProviderConfigDetail(_ context.Context, providerConfigID, tenantID string) (pgstatus.ProviderConfigDetail, bool, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigDetail{}, false, err
	}
	d, ok := f.details[key(tenantID, providerConfigID)]
	return d, ok, nil
}

func (f *fakeStore) CreateProviderConfig(_ context.Context, c pgstatus.ProviderConfigCreate) (pgstatus.ProviderConfigWriteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	k := key(c.TenantID, c.ProviderConfigID)
	if _, exists := f.details[k]; exists {
		return pgstatus.ProviderConfigWriteResult{}, pgstatus.ErrProviderConfigDuplicateKey
	}
	f.creates++
	f.details[k] = pgstatus.ProviderConfigDetail{
		ProviderConfigID: c.ProviderConfigID,
		TenantID:         c.TenantID,
		ProviderKind:     c.ProviderKind,
		Status:           "draft",
		ActiveRevisionID: c.RevisionID,
		Configuration:    c.Configuration,
		HasSecret:        true,
		DisplayLabel:     c.DisplayLabel,
		BrandPreset:      c.BrandPreset,
	}
	f.revisions[k] = append(f.revisions[k], c.RevisionID)
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: c.ProviderConfigID, RevisionID: c.RevisionID, Status: "draft", Found: true, Changed: true}, nil
}

func (f *fakeStore) UpdateProviderConfig(_ context.Context, u pgstatus.ProviderConfigUpdate) (pgstatus.ProviderConfigWriteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	k := key(u.TenantID, u.ProviderConfigID)
	d, ok := f.details[k]
	if !ok {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	if u.ProviderKind != "" && u.ProviderKind != d.ProviderKind {
		return pgstatus.ProviderConfigWriteResult{}, pgstatus.ErrProviderConfigKindMismatch
	}
	for _, rev := range f.revisions[k] {
		if rev == u.RevisionID {
			return pgstatus.ProviderConfigWriteResult{}, fmt.Errorf("insert provider config revision: duplicate revision")
		}
	}
	f.updates++
	d.Status = "draft"
	d.ActiveRevisionID = u.RevisionID
	d.Configuration = u.Configuration
	d.HasSecret = true
	if u.DisplayLabel != nil {
		d.DisplayLabel = *u.DisplayLabel
	}
	if u.BrandPreset != nil {
		d.BrandPreset = *u.BrandPreset
	}
	f.details[k] = d
	f.revisions[k] = append(f.revisions[k], u.RevisionID)
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: u.ProviderConfigID, RevisionID: u.RevisionID, Status: "draft", Found: true, Changed: true}, nil
}

func (f *fakeStore) RevertProviderConfig(_ context.Context, r pgstatus.ProviderConfigRevert) (pgstatus.ProviderConfigWriteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	k := key(r.TenantID, r.ProviderConfigID)
	d, ok := f.details[k]
	if !ok {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	exists := false
	for _, rev := range f.revisions[k] {
		if rev == r.TargetRevisionID {
			exists = true
		}
	}
	if !exists {
		return pgstatus.ProviderConfigWriteResult{}, pgstatus.ErrProviderConfigRevisionNotFound
	}
	f.reverts++
	changed := d.ActiveRevisionID != r.TargetRevisionID
	d.ActiveRevisionID = r.TargetRevisionID
	d.Status = "draft"
	f.details[k] = d
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: r.ProviderConfigID, RevisionID: r.TargetRevisionID, Status: "draft", Found: true, Changed: changed}, nil
}

func (f *fakeStore) EnableProviderConfig(_ context.Context, e pgstatus.ProviderConfigEnable) (pgstatus.ProviderConfigWriteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	k := key(e.TenantID, e.ProviderConfigID)
	d, ok := f.details[k]
	if !ok {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	if d.ActiveRevisionID != e.ExpectedActiveRevisionID {
		return pgstatus.ProviderConfigWriteResult{}, pgstatus.ErrProviderConfigRevisionChanged
	}
	f.enables++
	d.Status = "active"
	f.details[k] = d
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: e.ProviderConfigID, Status: "active", Found: true, Changed: true}, nil
}

// DisableProviderConfig mirrors the real store: it flips a found row to
// draft and reports Changed=true even when the row was already draft (the
// real setProviderConfigStatus compares the post-write status to the
// target, so Changed is not a no-op signal and the reconciler must not
// lean on it).
func (f *fakeStore) DisableProviderConfig(_ context.Context, d pgstatus.ProviderConfigDisable) (pgstatus.ProviderConfigWriteResult, error) {
	f.disableReqs = append(f.disableReqs, d)
	if err := f.failDisable; err != nil {
		f.failDisable = nil
		return pgstatus.ProviderConfigWriteResult{}, err
	}
	if f.disableVanishes {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	k := key(d.TenantID, d.ProviderConfigID)
	row, ok := f.details[k]
	if !ok {
		return pgstatus.ProviderConfigWriteResult{Found: false}, nil
	}
	f.disables++
	row.Status = "draft"
	f.details[k] = row
	return pgstatus.ProviderConfigWriteResult{ProviderConfigID: d.ProviderConfigID, RevisionID: row.ActiveRevisionID, Status: "draft", Found: true, Changed: true}, nil
}

func (f *fakeStore) ListProviderConfigRevisions(_ context.Context, providerConfigID, tenantID string) ([]pgstatus.ProviderConfigRevisionItem, error) {
	if err := f.injected(); err != nil {
		return nil, err
	}
	k := key(tenantID, providerConfigID)
	items := make([]pgstatus.ProviderConfigRevisionItem, 0, len(f.revisions[k]))
	for _, rev := range f.revisions[k] {
		items = append(items, pgstatus.ProviderConfigRevisionItem{RevisionID: rev, HasSecret: true})
	}
	return items, nil
}

func (f *fakeStore) CreateAdminIdPGroupMapping(_ context.Context, c pgstatus.AdminIdPGroupMappingCreate) (pgstatus.AdminIdPGroupMappingCreateResult, error) {
	f.mapCreateCalls++
	if err := f.injected(); err != nil {
		return pgstatus.AdminIdPGroupMappingCreateResult{}, err
	}
	d, ok := f.details[key(c.TenantID, c.ProviderConfigID)]
	if !ok || d.Status != "active" {
		return pgstatus.AdminIdPGroupMappingCreateResult{ProviderValid: false}, nil
	}
	if !f.roles[c.RoleID] {
		return pgstatus.AdminIdPGroupMappingCreateResult{ProviderValid: true, RoleValid: false}, nil
	}
	ref := mappingRef(c.ProviderConfigID, c.TenantID, c.WorkspaceID, c.RoleID, c.ExternalGroupHash)
	for _, m := range f.mappings {
		if m.MappingRef == ref {
			return pgstatus.AdminIdPGroupMappingCreateResult{ProviderValid: true, RoleValid: true, Created: false, MappingRef: ref, Status: "active"}, nil
		}
	}
	f.mapAdds++
	f.mappings = append(f.mappings, pgstatus.AdminIdPGroupMappingListItem{
		MappingRef:       ref,
		ProviderConfigID: c.ProviderConfigID,
		RoleID:           c.RoleID,
		Status:           "active",
		TenantID:         c.TenantID,
		WorkspaceID:      c.WorkspaceID,
	})
	return pgstatus.AdminIdPGroupMappingCreateResult{ProviderValid: true, RoleValid: true, Created: true, MappingRef: ref, Status: "active"}, nil
}

func (f *fakeStore) DeleteAdminIdPGroupMapping(_ context.Context, d pgstatus.AdminIdPGroupMappingDelete) (pgstatus.AdminIdPGroupMappingDeleteResult, error) {
	if err := f.injected(); err != nil {
		return pgstatus.AdminIdPGroupMappingDeleteResult{}, err
	}
	for i, m := range f.mappings {
		if m.MappingRef == d.MappingRef && m.TenantID == d.TenantID && m.WorkspaceID == d.WorkspaceID {
			f.mapDels++
			f.mappings = append(f.mappings[:i], f.mappings[i+1:]...)
			return pgstatus.AdminIdPGroupMappingDeleteResult{Found: true, Deleted: true}, nil
		}
	}
	return pgstatus.AdminIdPGroupMappingDeleteResult{Found: false, Deleted: false}, nil
}

func (f *fakeStore) ListAdminIdPGroupMappingsPage(_ context.Context, tenantID, workspaceID, afterRef string, limit int) ([]pgstatus.AdminIdPGroupMappingListItem, error) {
	if err := f.injected(); err != nil {
		return nil, err
	}
	var out []pgstatus.AdminIdPGroupMappingListItem
	seen := afterRef == ""
	for _, m := range f.mappings {
		if !seen {
			if m.MappingRef == afterRef {
				seen = true
			}
			continue
		}
		if m.TenantID != tenantID || m.WorkspaceID != workspaceID {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// fakeAudit records appended governance audit events.
type fakeAudit struct {
	events []governanceaudit.Event
	err    error
}

// Append normalizes and records events or returns the configured error.
// Running governanceaudit.NormalizeEvent mirrors the real audit store so any
// invalid correlation id, reason code, or field fails tests immediately.
func (a *fakeAudit) Append(_ context.Context, events []governanceaudit.Event) error {
	if a.err != nil {
		return a.err
	}
	normalized := make([]governanceaudit.Event, 0, len(events))
	for _, ev := range events {
		norm, err := governanceaudit.NormalizeEvent(ev)
		if err != nil {
			return err
		}
		normalized = append(normalized, norm)
	}
	a.events = append(a.events, normalized...)
	return nil
}

// errBoom is the generic injected store failure.
var errBoom = errors.New("boom")

// testKeyring builds a real keyring from a throwaway 32-byte key.
func testKeyring(t *testing.T) *secretcrypto.Keyring {
	t.Helper()
	encoded := base64.StdEncoding.EncodeToString(make([]byte, 32))
	kr, err := secretcrypto.KeyringFromEnv(func(name string) string {
		if name == "ESHU_AUTH_SECRET_ENC_KEY" {
			return encoded
		}
		return ""
	})
	if err != nil {
		t.Fatalf("KeyringFromEnv: %v", err)
	}
	return kr
}

// testRevisionMAC returns the revision-id MAC buildDesired expects, over
// the same throwaway key testKeyring uses.
func testRevisionMAC(t *testing.T) func(string) string {
	t.Helper()
	kr := testKeyring(t)
	return func(payload string) string {
		return kr.MACWithPurpose(revisionMACPurpose, []byte(payload))
	}
}

// testReconciler assembles a reconciler with a fixed clock and quiet logger.
func testReconciler(store Store, kr *secretcrypto.Keyring, audit AuditAppender) *Reconciler {
	return &Reconciler{
		Store:   store,
		Keyring: kr,
		Logger:  slog.New(slog.DiscardHandler),
		Audit:   audit,
		Now:     func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
}

// envGet adapts a map to the getenv shape production wiring passes.
func envGet(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}
