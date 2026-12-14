// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// externalProvisionFakeDB drives EnsureExternalIdentityUser's Go control flow
// and SQL shape without a real Postgres. Real lock and conflict behavior is
// proven by identity_external_provision_live_test.go when a DSN is set.
type externalProvisionFakeDB struct {
	existingUserID string // returned by the user select
	userUsable     bool
	membershipRows int // rows RETURNING from the membership upsert
	effectiveRoles int

	statements []externalProvisionStatement
	committed  bool
	rolledBack bool
}

type externalProvisionStatement struct {
	query string
	args  []any
}

func (f *externalProvisionFakeDB) record(query string, args []any) {
	f.statements = append(f.statements, externalProvisionStatement{query: query, args: args})
}

func (f *externalProvisionFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.record(query, args)
	return affectedResult{affected: 1}, nil
}

func (f *externalProvisionFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.record(query, args)
	switch {
	case strings.Contains(query, "FROM identity_users"):
		return &scalarRows{data: [][]any{{f.existingUserID, f.userUsable}}}, nil
	case strings.Contains(query, "INSERT INTO identity_tenant_memberships"):
		rows := make([][]any, f.membershipRows)
		for i := range rows {
			rows[i] = []any{1}
		}
		return &scalarRows{data: rows}, nil
	case strings.Contains(query, "SELECT COUNT(*)"):
		return &scalarRows{data: [][]any{{f.effectiveRoles}}}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

// Begin makes the fake a db.Beginner.
func (f *externalProvisionFakeDB) Begin(context.Context) (db.Transaction, error) {
	return &externalProvisionFakeTx{f: f}, nil
}

type externalProvisionFakeTx struct{ f *externalProvisionFakeDB }

func (t *externalProvisionFakeTx) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return t.f.ExecContext(ctx, q, a...)
}

func (t *externalProvisionFakeTx) QueryContext(ctx context.Context, q string, a ...any) (db.Rows, error) {
	return t.f.QueryContext(ctx, q, a...)
}
func (t *externalProvisionFakeTx) Commit() error   { t.f.committed = true; return nil }
func (t *externalProvisionFakeTx) Rollback() error { t.f.rolledBack = true; return nil }

// externalProvisionNoBeginDB hides Begin so the store sees a non-transactional
// handle.
type externalProvisionNoBeginDB struct{ inner *externalProvisionFakeDB }

func (n externalProvisionNoBeginDB) ExecContext(ctx context.Context, q string, a ...any) (sql.Result, error) {
	return n.inner.ExecContext(ctx, q, a...)
}

func (n externalProvisionNoBeginDB) QueryContext(ctx context.Context, q string, a ...any) (db.Rows, error) {
	return n.inner.QueryContext(ctx, q, a...)
}

func validExternalProvision() ExternalIdentityProvision {
	return ExternalIdentityProvision{
		NewUserID:          "user-new",
		TenantID:           "tenant-1",
		WorkspaceID:        "workspace-1",
		SubjectIDHash:      "sha256:subject",
		Source:             ExternalIdentitySourceGitHub,
		PolicyRevisionHash: "sha256:policy",
		RoleIDs:            []string{"developer", " developer ", "reader", ""},
		ObservedAt:         time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
	}
}

func (f *externalProvisionFakeDB) queryTexts() []string {
	texts := make([]string, 0, len(f.statements))
	for _, s := range f.statements {
		texts = append(texts, s.query)
	}
	return texts
}

func TestEnsureExternalIdentityUserProvisionsInLockedOrder(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 2}
	store := NewIdentitySubjectStore(fake)

	userID, err := store.EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if err != nil {
		t.Fatalf("EnsureExternalIdentityUser() error = %v, want nil", err)
	}
	if userID != "user-new" {
		t.Fatalf("userID = %q, want user-new", userID)
	}
	if !fake.committed || fake.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want committed only", fake.committed, fake.rolledBack)
	}
	want := []string{
		externalIdentityProvisionLockQuery,
		insertExternalIdentityUserQuery,
		selectExternalIdentityUserQuery,
		upsertExternalIdentityMembershipQuery,
		upsertExternalIdentityRolesQuery,
		revokeStaleExternalIdentityRolesQuery,
		countExternalIdentityEffectiveRolesQuery,
	}
	got := fake.queryTexts()
	if len(got) != len(want) {
		t.Fatalf("statements = %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statement %d = %q, want %q", i, got[i], want[i])
		}
	}
	if lockKey, _ := fake.statements[0].args[0].(string); !strings.Contains(lockKey, "sha256:subject") {
		t.Fatalf("lock key = %q, want it keyed on the subject hash", lockKey)
	}
}

func TestEnsureExternalIdentityUserPassesCleanedRolesAndSource(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 1}
	store := NewIdentitySubjectStore(fake)

	if _, err := store.EnsureExternalIdentityUser(context.Background(), validExternalProvision()); err != nil {
		t.Fatalf("error = %v", err)
	}
	roles, _ := fake.statements[4].args[6].([]string)
	if len(roles) != 2 || roles[0] != "developer" || roles[1] != "reader" {
		t.Fatalf("role args = %#v, want deduplicated [developer reader]", fake.statements[4].args[6])
	}
	if source := fake.statements[4].args[3]; source != string(ExternalIdentitySourceGitHub) {
		t.Fatalf("assignment source = %v, want %s", source, ExternalIdentitySourceGitHub)
	}
	if hash := fake.statements[4].args[4]; hash != "sha256:policy" {
		t.Fatalf("policy revision = %v, want the session hash on every role row", hash)
	}
}

func TestEnsureExternalIdentityUserNeverWritesLocalCredentials(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 1}
	store := NewIdentitySubjectStore(fake)
	if _, err := store.EnsureExternalIdentityUser(context.Background(), validExternalProvision()); err != nil {
		t.Fatalf("error = %v", err)
	}
	for _, text := range fake.queryTexts() {
		if strings.Contains(text, "INSERT INTO identity_local_credentials") || strings.Contains(text, "UPDATE identity_local_credentials") ||
			strings.Contains(text, "identity_mfa_factors") {
			t.Fatalf("provisioning wrote a local credential or MFA table: %s", text)
		}
	}
}

func TestEnsureExternalIdentityUserReturnsExistingUserID(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-existing", userUsable: true, membershipRows: 1, effectiveRoles: 1}
	userID, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if userID != "user-existing" {
		t.Fatalf("userID = %q, want the already-provisioned user, not the candidate id", userID)
	}
}

func TestEnsureExternalIdentityUserRefusesUnusableUser(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-off", userUsable: false, membershipRows: 1, effectiveRoles: 1}
	_, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("error = %v, want ErrExternalIdentityInactive", err)
	}
	if fake.committed || !fake.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want rollback only", fake.committed, fake.rolledBack)
	}
	for _, text := range fake.queryTexts() {
		if strings.Contains(text, "identity_tenant_memberships") || strings.Contains(text, "identity_membership_roles") {
			t.Fatalf("a disabled user must not reach membership or role writes: %s", text)
		}
	}
}

func TestEnsureExternalIdentityUserRefusesInactiveMembership(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 0, effectiveRoles: 1}
	_, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if !errors.Is(err, ErrExternalIdentityInactive) {
		t.Fatalf("error = %v, want ErrExternalIdentityInactive", err)
	}
	if fake.committed || !fake.rolledBack {
		t.Fatalf("committed=%v rolledBack=%v, want rollback only", fake.committed, fake.rolledBack)
	}
	for _, text := range fake.queryTexts() {
		if text == upsertExternalIdentityRolesQuery {
			t.Fatal("roles were written for a subject whose membership is disabled")
		}
	}
}

func TestEnsureExternalIdentityUserCommitsRevocationBeforeRefusingNoRoles(t *testing.T) {
	t.Parallel()
	fake := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 0}
	userID, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if !errors.Is(err, ErrExternalIdentityNoDurableRoles) {
		t.Fatalf("error = %v, want ErrExternalIdentityNoDurableRoles", err)
	}
	if userID != "user-new" {
		t.Fatalf("userID = %q, want it returned alongside the refusal", userID)
	}
	if !fake.committed {
		t.Fatal("stale-role revocation must commit even when no role remains")
	}
}

func TestEnsureExternalIdentityUserRequiresTransactionalDatabase(t *testing.T) {
	t.Parallel()
	inner := &externalProvisionFakeDB{existingUserID: "user-new", userUsable: true, membershipRows: 1, effectiveRoles: 1}
	store := NewIdentitySubjectStore(externalProvisionNoBeginDB{inner: inner})
	_, err := store.EnsureExternalIdentityUser(context.Background(), validExternalProvision())
	if !errors.Is(err, ErrLocalIdentityTransactionRequired) {
		t.Fatalf("error = %v, want ErrLocalIdentityTransactionRequired", err)
	}
	if len(inner.statements) != 0 {
		t.Fatalf("statements ran outside a transaction: %v", inner.queryTexts())
	}
}

func TestEnsureExternalIdentityUserRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*ExternalIdentityProvision){
		"user id":     func(p *ExternalIdentityProvision) { p.NewUserID = " " },
		"tenant":      func(p *ExternalIdentityProvision) { p.TenantID = "" },
		"workspace":   func(p *ExternalIdentityProvision) { p.WorkspaceID = "" },
		"subject":     func(p *ExternalIdentityProvision) { p.SubjectIDHash = "" },
		"policy":      func(p *ExternalIdentityProvision) { p.PolicyRevisionHash = "" },
		"source":      func(p *ExternalIdentityProvision) { p.Source = "local_password" },
		"roles":       func(p *ExternalIdentityProvision) { p.RoleIDs = []string{" ", ""} },
		"observed at": func(p *ExternalIdentityProvision) { p.ObservedAt = time.Time{} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &externalProvisionFakeDB{existingUserID: "u", userUsable: true, membershipRows: 1, effectiveRoles: 1}
			p := validExternalProvision()
			mutate(&p)
			if _, err := NewIdentitySubjectStore(fake).EnsureExternalIdentityUser(context.Background(), p); err == nil {
				t.Fatal("error = nil, want a validation error")
			}
			if len(fake.statements) != 0 {
				t.Fatalf("invalid input reached the database: %v", fake.queryTexts())
			}
		})
	}
}

func TestExternalIdentitySourcesAreDistinctAndNonLocal(t *testing.T) {
	t.Parallel()
	if ExternalIdentitySourceGitHub == ExternalIdentitySourceOIDC {
		t.Fatal("github and oidc sources must differ so a stale-role sweep never crosses providers")
	}
	for _, source := range []ExternalIdentitySource{ExternalIdentitySourceGitHub, ExternalIdentitySourceOIDC} {
		if strings.Contains(string(source), "bootstrap") || strings.Contains(string(source), "local") {
			t.Fatalf("source %q collides with operator/local assignment sources", source)
		}
	}
}

func TestExternalIdentitySourceForSubjectClass(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		want ExternalIdentitySource
		ok   bool
	}{
		"external_github_user": {ExternalIdentitySourceGitHub, true},
		"external_oidc_user":   {ExternalIdentitySourceOIDC, true},
		"external_saml":        {"", false}, // SAML subjects are durable already and must not sync.
		"local_user":           {"", false},
		"":                     {"", false},
	}
	for class, tc := range cases {
		got, ok := ExternalIdentitySourceForSubjectClass(class)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("ExternalIdentitySourceForSubjectClass(%q) = (%q, %v), want (%q, %v)", class, got, ok, tc.want, tc.ok)
		}
	}
}

// TestExternalIdentitySQLContracts pins the statement properties that make the
// sync safe; the real-Postgres gates prove their behavior when a DSN is set.
func TestExternalIdentitySQLContracts(t *testing.T) {
	t.Parallel()
	contains := map[string][]string{
		selectExternalIdentityUserQuery: {
			"identity_local_credentials", // never adopt a local account.
			"disabled_at IS NULL", "tombstoned_at IS NULL",
		},
		upsertExternalIdentityRolesQuery: {
			"identity_membership_roles.status = 'active'",                  // an operator revoke is never revived.
			"assignment_source = EXCLUDED.assignment_source || ':revoked'", // only a sync-revoked row revives.
			"r.status = 'active'", "ORDER BY r.role_id ASC", "ANY($7::text[])",
		},
		revokeStaleExternalIdentityRolesQuery: {
			"assignment_source = assignment_source || ':revoked'", "assignment_source = $4", "NOT (role_id = ANY($6::text[]))",
		},
		upsertExternalIdentityMembershipQuery: {
			"identity_tenant_memberships.disabled_at IS NULL", "identity_tenant_memberships.tombstoned_at IS NULL", "RETURNING 1",
			// A future-dated or expired membership is never refreshed into use (#12783).
			"identity_tenant_memberships.effective_at <= GREATEST(EXCLUDED.effective_at, clock_timestamp())",
			"identity_tenant_memberships.expires_at > GREATEST(EXCLUDED.effective_at, clock_timestamp())",
		},
	}
	for query, wants := range contains {
		for _, want := range wants {
			if !strings.Contains(query, want) {
				t.Fatalf("statement is missing %q:\n%s", want, query)
			}
		}
	}
}
