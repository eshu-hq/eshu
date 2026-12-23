// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestSeedBuiltInAuthorizationCatalogIsIdempotentAndCatalogBacked(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{}
	store := NewIdentitySubjectStore(db)
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 2; i++ {
		if err := store.SeedBuiltInAuthorizationCatalog(
			context.Background(), "tenant_a", "sha256:policy", now,
		); err != nil {
			t.Fatalf("SeedBuiltInAuthorizationCatalog() call %d error = %v", i+1, err)
		}
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_roles"); got != 14 {
		t.Fatalf("role seed exec count = %d, want 14", got)
	}
	if !db.committed {
		t.Fatal("seed did not commit its transaction")
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_role_grants"); got < 2 {
		t.Fatalf("grant seed exec count = %d, want grants from both calls", got)
	}
	for _, exec := range db.execs {
		if strings.Contains(exec.query, "INSERT INTO identity_role_grants") &&
			!strings.Contains(exec.query, "ON CONFLICT (tenant_id, role_id, grant_id) DO NOTHING") {
			t.Fatalf("grant seed is not insert-only:\n%s", exec.query)
		}
	}
}

func TestSeedBuiltInAuthorizationRoleQueryUsesBareConflictArbiter(t *testing.T) {
	t.Parallel()

	if !strings.Contains(seedBuiltInAuthorizationRoleQuery, "ON CONFLICT DO NOTHING") {
		t.Fatalf("role seed query = %q, want bare ON CONFLICT DO NOTHING", seedBuiltInAuthorizationRoleQuery)
	}
	if strings.Contains(seedBuiltInAuthorizationRoleQuery, "ON CONFLICT (tenant_id, role_id)") {
		t.Fatalf("role seed query narrows to the PK arbiter, which leaks 23505 on identity_roles_tenant_key_idx:\n%s",
			seedBuiltInAuthorizationRoleQuery)
	}
}

func TestReconcileBuiltInAuthorizationCatalogBackfillsActiveTenants(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{"tenant_existing", "sha256:existing-policy"}},
		}},
	}}
	tenantCount, err := NewIdentitySubjectStore(db).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if err != nil {
		t.Fatalf("ReconcileBuiltInAuthorizationCatalog() error = %v", err)
	}
	if tenantCount != 1 {
		t.Fatalf("reconciled tenant count = %d, want 1", tenantCount)
	}
	if len(db.queries) != 1 || !strings.Contains(db.queries[0].query, "FROM tenants") {
		t.Fatalf("tenant reconciliation query = %#v, want active tenant scan", db.queries)
	}
	if got := countCatalogExecs(db.execs, "INSERT INTO identity_roles"); got != 7 {
		t.Fatalf("backfill role exec count = %d, want seven roles", got)
	}
	if countCatalogExecs(db.execs, "INSERT INTO identity_role_grants") == 0 {
		t.Fatal("backfill inserted no catalog grants")
	}
}

func TestReconcileBuiltInAuthorizationCatalogDefaultsLegacyPolicyRevision(t *testing.T) {
	t.Parallel()

	db := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{"legacy_tenant", ""}},
		}},
	}}
	tenantCount, err := NewIdentitySubjectStore(db).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if err != nil {
		t.Fatalf("ReconcileBuiltInAuthorizationCatalog() error = %v", err)
	}
	if tenantCount != 1 {
		t.Fatalf("reconciled tenant count = %d, want 1", tenantCount)
	}
	foundDefault := false
	for _, exec := range db.execs {
		for _, arg := range exec.args {
			if arg == defaultAuthorizationCatalogPolicyRevisionHash {
				foundDefault = true
			}
		}
	}
	if !foundDefault {
		t.Fatalf("legacy tenant seed did not use default policy revision %q", defaultAuthorizationCatalogPolicyRevisionHash)
	}
}

func TestCatalogAuthorizationGrantsMatchEveryBuiltInRole(t *testing.T) {
	t.Parallel()

	catalog, err := capabilitycatalog.Load()
	if err != nil {
		t.Fatalf("capabilitycatalog.Load() error = %v", err)
	}
	got := catalogPermissionSnapshot(catalog.Authorization)
	want := map[string]map[string][]string{
		"owner": {
			"admin.manage":          {"admin_metadata"},
			"admin_recovery":        {"admin_metadata", "status_metadata"},
			"ask_search":            {"ask_reasoning", "documentation_semantic", "source_content"},
			"audit_export":          {"audit_sensitive"},
			"cloud_iac":             {"cloud_iac"},
			"docs_semantic":         {"documentation_semantic"},
			"identity_admin":        {"admin_metadata"},
			"operations_status":     {"catalog_metadata", "status_metadata"},
			"operator_dead_letters": {"repository_metadata", "service_runtime", "status_metadata"},
			"repository_content":    {"repository_metadata", "source_content"},
			"roles_grants":          {"admin_metadata", "catalog_metadata"},
			"secrets_iam":           {"secret_iam_risk"},
			"service_runtime":       {"repository_metadata", "service_runtime", "status_metadata"},
			"supply_chain":          {"supply_chain_security"},
			"tokens":                {"token_metadata"},
		},
		"tenant_admin": {
			"admin.manage":      {"admin_metadata"},
			"identity_admin":    {"admin_metadata"},
			"operations_status": {"catalog_metadata", "status_metadata"},
			"roles_grants":      {"admin_metadata", "catalog_metadata"},
			"tokens":            {"token_metadata"},
		},
		"developer": {
			"ask_search":         {"ask_reasoning", "documentation_semantic", "source_content"},
			"docs_semantic":      {"documentation_semantic"},
			"repository_content": {"repository_metadata", "source_content"},
			"service_runtime":    {"repository_metadata", "service_runtime"},
		},
		"operator": {
			"admin_recovery":        {"admin_metadata", "status_metadata"},
			"operations_status":     {"catalog_metadata", "status_metadata"},
			"operator_dead_letters": {"repository_metadata", "service_runtime", "status_metadata"},
			"service_runtime":       {"repository_metadata", "service_runtime", "status_metadata"},
		},
		"security_analyst": {
			"audit_export": {"audit_sensitive"},
			"cloud_iac":    {"cloud_iac"},
			"secrets_iam":  {"secret_iam_risk"},
			"supply_chain": {"supply_chain_security"},
		},
		"auditor": {
			"audit_export":      {"audit_sensitive", "status_metadata"},
			"operations_status": {"catalog_metadata", "status_metadata"},
		},
		"sensitive_data_reader": {
			"sensitive.data.read": {"ask_reasoning", "audit_sensitive", "cloud_iac", "documentation_semantic", "secret_iam_risk", "source_content", "supply_chain_security"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog permission snapshot = %#v, want %#v", got, want)
	}
}

func catalogPermissionSnapshot(catalog capabilitycatalog.AuthorizationCatalog) map[string]map[string][]string {
	snapshot := make(map[string]map[string]map[string]struct{})
	for _, grant := range catalogAuthorizationGrants(catalog) {
		if snapshot[grant.roleID] == nil {
			snapshot[grant.roleID] = make(map[string]map[string]struct{})
		}
		if snapshot[grant.roleID][grant.feature] == nil {
			snapshot[grant.roleID][grant.feature] = make(map[string]struct{})
		}
		snapshot[grant.roleID][grant.feature][grant.dataClass] = struct{}{}
	}
	result := make(map[string]map[string][]string, len(snapshot))
	for role, features := range snapshot {
		result[role] = make(map[string][]string, len(features))
		for feature, dataClasses := range features {
			for dataClass := range dataClasses {
				result[role][feature] = append(result[role][feature], dataClass)
			}
			sort.Strings(result[role][feature])
		}
	}
	return result
}

func countCatalogExecs(execs []fakeExecCall, want string) int {
	count := 0
	for _, exec := range execs {
		if strings.Contains(exec.query, want) {
			count++
		}
	}
	return count
}

func TestCatalogAuthorizationGrantsSortedDeterministically(t *testing.T) {
	t.Parallel()

	grants := catalogAuthorizationGrants(capabilitycatalog.AuthorizationCatalog{
		Roles: []capabilitycatalog.BuiltInRole{
			{
				Role: "z_role",
				Grants: []capabilitycatalog.RoleGrant{
					{Action: "act_b", DataClasses: []string{"dc_b", "dc_a"}, ScopeLevels: []string{"tenant"}},
					{Action: "act_a", DataClasses: []string{"dc_a"}, ScopeLevels: []string{"tenant"}},
				},
			},
			{
				Role: "a_role",
				Grants: []capabilitycatalog.RoleGrant{
					{Action: "act_b", DataClasses: []string{"dc_b", "dc_a"}, ScopeLevels: []string{"tenant"}},
				},
			},
		},
	})
	if len(grants) != 5 {
		t.Fatalf("grant count = %d, want 5", len(grants))
	}
	for i := 1; i < len(grants); i++ {
		prev, cur := grants[i-1], grants[i]
		if prev.roleID > cur.roleID || (prev.roleID == cur.roleID && prev.grantID >= cur.grantID) {
			t.Fatalf("grants[%d]=%+v not strictly before grants[%d]=%+v", i-1, prev, i, cur)
		}
	}
}

func TestSeedBuiltInAuthorizationCatalogRejectsMissingInputs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	store := NewIdentitySubjectStore(&fakeExecQueryer{})
	cases := []struct {
		name               string
		tenantID           string
		policyRevisionHash string
		createdAt          time.Time
	}{
		{name: "blank tenant", tenantID: " ", policyRevisionHash: "sha256:policy", createdAt: now},
		{name: "blank policy hash", tenantID: "tenant_a", policyRevisionHash: " ", createdAt: now},
		{name: "zero created_at", tenantID: "tenant_a", policyRevisionHash: "sha256:policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := store.SeedBuiltInAuthorizationCatalog(context.Background(), tc.tenantID, tc.policyRevisionHash, tc.createdAt)
			if err == nil || errors.Is(err, ErrLocalIdentityTransactionRequired) {
				t.Fatalf("SeedBuiltInAuthorizationCatalog(%s) = %v, want missing-input error before transaction check", tc.name, err)
			}
		})
	}
}

func TestSeedBuiltInAuthorizationCatalogWrapsCatalogLoadError(t *testing.T) {
	sentinel := errors.New("catalog load boom")
	prev := loadAuthorizationCatalog
	loadAuthorizationCatalog = func() (capabilitycatalog.Catalog, error) {
		return capabilitycatalog.Catalog{}, sentinel
	}
	t.Cleanup(func() { loadAuthorizationCatalog = prev })

	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	err := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{}).SeedBuiltInAuthorizationCatalog(context.Background(), "tenant_a", "sha256:policy", now)
	if !errors.Is(err, sentinel) {
		t.Fatalf("SeedBuiltInAuthorizationCatalog() error = %v, want wrapped %v", err, sentinel)
	}
}

func TestSeedBuiltInAuthorizationCatalogWrapsExecErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	roleErr := errors.New("role exec boom")
	err := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		execErrors: []error{nil, roleErr},
	}}).SeedBuiltInAuthorizationCatalog(context.Background(), "tenant_a", "sha256:policy", now)
	if !errors.Is(err, roleErr) {
		t.Fatalf("role insert error = %v, want wrapped %v", err, roleErr)
	}

	catalog, loadErr := capabilitycatalog.Load()
	if loadErr != nil {
		t.Fatalf("capabilitycatalog.Load() error = %v", loadErr)
	}
	grantErr := errors.New("grant exec boom")
	execErrs := make([]error, 2*len(catalog.Authorization.Roles)+1)
	execErrs[2*len(catalog.Authorization.Roles)] = grantErr
	err = NewIdentitySubjectStore(&fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		execErrors: execErrs,
	}}).SeedBuiltInAuthorizationCatalog(context.Background(), "tenant_a", "sha256:policy", now)
	if !errors.Is(err, grantErr) {
		t.Fatalf("grant insert error = %v, want wrapped %v", err, grantErr)
	}
}

func TestSeedBuiltInAuthorizationCatalogTransactionBoundaries(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := NewIdentitySubjectStore(&fakeExecQueryer{}).SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); !errors.Is(err, ErrLocalIdentityTransactionRequired) {
		t.Fatalf("bare ExecQueryer error = %v, want ErrLocalIdentityTransactionRequired", err)
	}
	beginnerDB := &fakeBeginnerExecQueryer{}
	if err := NewIdentitySubjectStore(beginnerDB).SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); err != nil {
		t.Fatalf("SeedBuiltInAuthorizationCatalog() error = %v", err)
	}
	if !beginnerDB.committed {
		t.Fatal("beginner seed did not commit")
	}
	var inserted []string
	for i, exec := range beginnerDB.execs {
		if !strings.Contains(exec.query, "INSERT INTO identity_roles") {
			continue
		}
		role, _ := exec.args[1].(string)
		inserted = append(inserted, role)
		if i == 0 || !strings.Contains(beginnerDB.execs[i-1].query, "pg_advisory_xact_lock") {
			t.Fatalf("role %q insert not immediately preceded by advisory lock: %#v", role, beginnerDB.execs[max(0, i-1):i+1])
		}
		if got, want := beginnerDB.execs[i-1].args[0], localIdentityRoleUpsertAdvisoryLockKey("tenant_a", role); got != want {
			t.Fatalf("lock key before %q = %v, want %v", role, got, want)
		}
	}
	if !sort.SliceIsSorted(inserted, func(i, j int) bool { return inserted[i] < inserted[j] }) || len(inserted) != 7 {
		t.Fatalf("inserted roles = %v, want 7 sorted ascending", inserted)
	}
	lockErr := errors.New("lock boom")
	lockDB := &fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{execErrors: []error{lockErr}}}
	if err := NewIdentitySubjectStore(lockDB).SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); !errors.Is(err, lockErr) || !strings.Contains(err.Error(), `"auditor"`) {
		t.Fatalf("lock error = %v, want wrapped %v naming auditor", err, lockErr)
	}
	if lockDB.committed || !lockDB.rolledBack {
		t.Fatalf("lock error tx committed=%v rolledBack=%v, want false/true", lockDB.committed, lockDB.rolledBack)
	}
	beginErr := errors.New("begin boom")
	if err := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{beginErr: beginErr}).SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); !errors.Is(err, beginErr) {
		t.Fatalf("begin error = %v, want wrapped %v", err, beginErr)
	}
	commitErr := errors.New("commit boom")
	if err := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{commitErr: commitErr}).SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); !errors.Is(err, commitErr) {
		t.Fatalf("commit error = %v, want wrapped %v", err, commitErr)
	}
	owner := &fakeBeginnerExecQueryer{}
	txStore := NewIdentitySubjectStore(&fakeTransaction{owner: owner})
	if err := txStore.SeedBuiltInAuthorizationCatalog(ctx, "tenant_a", "sha256:policy", now); err != nil {
		t.Fatalf("caller-owned tx seed error = %v", err)
	}
	if owner.committed || owner.rolledBack || len(owner.execs) == 0 {
		t.Fatalf("caller-owned tx committed=%v rolledBack=%v execs=%d, want inline only", owner.committed, owner.rolledBack, len(owner.execs))
	}
}

type catalogScanErrRows struct {
	called  bool
	scanErr error
}

func (r *catalogScanErrRows) Next() bool {
	if r.called {
		return false
	}
	r.called = true
	return true
}

func (r *catalogScanErrRows) Scan(...any) error { return r.scanErr }
func (r *catalogScanErrRows) Close() error      { return nil }
func (r *catalogScanErrRows) Err() error        { return nil }

func TestReconcileBuiltInAuthorizationCatalogWrapsErrors(t *testing.T) {
	t.Parallel()

	queryErr := errors.New("tenant query boom")
	_, err := NewIdentitySubjectStore(&fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: queryErr}},
	}).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryErr)
	}

	scanErr := errors.New("tenant scan boom")
	_, err = scanAuthorizationCatalogTenants(context.Background(), db.Rows(&catalogScanErrRows{scanErr: scanErr}))
	if !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}

	rowErr := errors.New("tenant rows iter boom")
	_, err = NewIdentitySubjectStore(&fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"tenant_a", "sha256:policy"}}, rowErr: rowErr}},
	}).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if !errors.Is(err, rowErr) {
		t.Fatalf("rows.Err() error = %v, want wrapped %v", err, rowErr)
	}

	seedErr := errors.New("tenant seed boom")
	_, err = NewIdentitySubjectStore(&fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{"tenant_a", "sha256:policy"}}}},
		execErrors:     []error{seedErr},
	}}).ReconcileBuiltInAuthorizationCatalog(context.Background())
	if !errors.Is(err, seedErr) {
		t.Fatalf("reconcile seed error = %v, want wrapped %v", err, seedErr)
	}
}

func TestBootstrapLocalIdentityWrapsAuthorizationCatalogSeedError(t *testing.T) {
	t.Parallel()

	seedErr := errors.New("bootstrap catalog seed boom")
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	fakeDB := &fakeBeginnerExecQueryer{
		fakeExecQueryer: fakeExecQueryer{
			queryResponses: []queueFakeRows{{rows: [][]any{{int64(0)}}}},
			execErrors:     []error{nil, nil, nil, nil, seedErr},
		},
	}
	err := NewIdentitySubjectStore(fakeDB).BootstrapLocalIdentity(context.Background(), LocalIdentityBootstrapRecord{
		TenantID:               "tenant_local",
		WorkspaceID:            "workspace_local",
		UserID:                 "user_owner",
		SubjectIDHash:          "sha256:owner-subject",
		ProfileHandleHash:      "sha256:owner-handle",
		PasswordHash:           "bcrypt:owner-password-hash",
		PasswordAlgorithm:      "bcrypt",
		PasswordParametersHash: "sha256:bcrypt-cost",
		MFAFactorID:            "mfa_owner",
		MFAFactorKind:          "recovery_code",
		MFACredentialHandle:    "handle:owner-mfa",
		RecoveryCodeHashes:     []string{"sha256:recovery-a"},
		PolicyRevisionHash:     "sha256:policy",
		CreatedAt:              now,
	})
	if !errors.Is(err, seedErr) {
		t.Fatalf("BootstrapLocalIdentity() error = %v, want wrapped %v", err, seedErr)
	}
}

func TestEnsureTenantCatalogForDeclarativeProvidersValidationAndErrors(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := NewIdentitySubjectStore(nil).EnsureTenantCatalogForDeclarativeProviders(ctx, "default", "default", "sha256:policy", now); err == nil {
		t.Fatal("nil db EnsureTenantCatalogForDeclarativeProviders() error = nil, want error")
	}
	for name, tc := range map[string][3]string{
		"blank tenant":    {" ", "default", "sha256:policy"},
		"blank workspace": {"default", " ", "sha256:policy"},
		"blank policy":    {"default", "default", " "},
	} {
		if err := NewIdentitySubjectStore(&fakeExecQueryer{}).EnsureTenantCatalogForDeclarativeProviders(ctx, tc[0], tc[1], tc[2], now); err == nil {
			t.Fatalf("%s: EnsureTenantCatalogForDeclarativeProviders() error = nil, want error", name)
		}
	}
	tenantErr := errors.New("tenant insert boom")
	if err := NewIdentitySubjectStore(&fakeExecQueryer{execErrors: []error{tenantErr}}).EnsureTenantCatalogForDeclarativeProviders(ctx, "default", "default", "sha256:policy", now); !errors.Is(err, tenantErr) {
		t.Fatalf("tenant error = %v, want wrapped %v", err, tenantErr)
	}
	workspaceErr := errors.New("workspace insert boom")
	if err := NewIdentitySubjectStore(&fakeExecQueryer{execErrors: []error{nil, workspaceErr}}).EnsureTenantCatalogForDeclarativeProviders(ctx, "default", "default", "sha256:policy", now); !errors.Is(err, workspaceErr) {
		t.Fatalf("workspace error = %v, want wrapped %v", err, workspaceErr)
	}
	seedErr := errors.New("catalog seed boom")
	if err := NewIdentitySubjectStore(&fakeBeginnerExecQueryer{fakeExecQueryer: fakeExecQueryer{execErrors: []error{nil, nil, seedErr}}}).EnsureTenantCatalogForDeclarativeProviders(ctx, "default", "default", "sha256:policy", now); !errors.Is(err, seedErr) {
		t.Fatalf("seed error = %v, want wrapped %v", err, seedErr)
	}
	happyDB := &fakeBeginnerExecQueryer{}
	if err := NewIdentitySubjectStore(happyDB).EnsureTenantCatalogForDeclarativeProviders(ctx, "default", "default", "sha256:policy", now); err != nil {
		t.Fatalf("happy EnsureTenantCatalogForDeclarativeProviders() error = %v", err)
	}
	if len(happyDB.execs) < 3 {
		t.Fatalf("execs = %d, want tenant + workspace + catalog statements", len(happyDB.execs))
	}
	if !strings.Contains(happyDB.execs[0].query, "ON CONFLICT (tenant_id) DO NOTHING") {
		t.Fatalf("tenant query must be conflict-safe DO NOTHING: %s", happyDB.execs[0].query)
	}
	if !strings.Contains(happyDB.execs[1].query, "ON CONFLICT (tenant_id, workspace_id) DO NOTHING") {
		t.Fatalf("workspace query must be conflict-safe DO NOTHING: %s", happyDB.execs[1].query)
	}
}
