// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Synthetic secret-shaped sentinels. These are not real credentials: they
// exist so the redaction canary below can prove no secret-shaped line text
// ever reaches a response body on any path.
//
// The AWS sentinel is built dynamically so no secret-shaped literal exists
// in source: redaction and review tooling mask such literals in displayed
// output, which made the canary unreadable (sentinel visually identical to
// the redaction marker). The runtime value still matches the standalone AWS
// pattern in secretStandalonePatterns, so the canary's strength is unchanged.
var (
	secretsMountSentinelAWS      = "AKIA" + strings.Repeat("Z", 16)
	secretsMountSentinelToken    = "sk_live_1234567890abcdef"
	secretsMountSentinelPassword = "s3cr3t-sentinel-value-9"
)

// hardcodedSecretsMountStore is a configurable secrets read stub for the
// mount seam tests: rows carry synthetic secret-shaped line text, source
// selects the side-table or legacy-scan label, and err forces the fixed
// 500 read-failure path.
type hardcodedSecretsMountStore struct {
	content.FakePortContentStore
	rows     []HardcodedSecretFindingRow
	source   HardcodedSecretReadSource
	err      error
	requests []HardcodedSecretInvestigationRequest
}

func (s *hardcodedSecretsMountStore) InvestigateHardcodedSecrets(
	ctx context.Context, req HardcodedSecretInvestigationRequest,
) ([]HardcodedSecretFindingRow, error) {
	rows, _, err := s.InvestigateHardcodedSecretsWithSource(ctx, req)
	return rows, err
}

func (s *hardcodedSecretsMountStore) InvestigateHardcodedSecretsWithSource(
	_ context.Context, req HardcodedSecretInvestigationRequest,
) ([]HardcodedSecretFindingRow, HardcodedSecretReadSource, error) {
	s.requests = append(s.requests, req)
	if s.err != nil {
		return nil, s.source, s.err
	}
	return append([]HardcodedSecretFindingRow(nil), s.rows...), s.source, nil
}

// hardcodedSecretsPlainOnlyMountStore satisfies only the plain investigator,
// proving the seam keeps the side-table default for a source-blind store.
type hardcodedSecretsPlainOnlyMountStore struct {
	content.FakePortContentStore
	rows []HardcodedSecretFindingRow
}

func (s *hardcodedSecretsPlainOnlyMountStore) InvestigateHardcodedSecrets(
	_ context.Context, _ HardcodedSecretInvestigationRequest,
) ([]HardcodedSecretFindingRow, error) {
	return append([]HardcodedSecretFindingRow(nil), s.rows...), nil
}

// secretsMountSentinelRows returns one finding per standalone redaction
// pattern plus a password-assignment shape, all carrying synthetic sentinels.
func secretsMountSentinelRows() []HardcodedSecretFindingRow {
	return []HardcodedSecretFindingRow{
		{
			RepoID: "repo-1", RelativePath: "cmd/api/config.go", Language: "go",
			LineNumber: 42, LineText: `awsKey := "` + secretsMountSentinelAWS + `"`,
			FindingKind: "aws_access_key", Confidence: "high", Severity: "critical",
		},
		{
			RepoID: "repo-1", RelativePath: "cmd/api/config.go", Language: "go",
			LineNumber: 43, LineText: `apiToken := "` + secretsMountSentinelToken + `"`,
			FindingKind: "api_token", Confidence: "high", Severity: "high",
		},
		{
			RepoID: "repo-1", RelativePath: "cmd/api/config.go", Language: "go",
			LineNumber: 44, LineText: `db_password = "` + secretsMountSentinelPassword + `"`,
			FindingKind: "password_literal", Confidence: "medium", Severity: "high",
		},
	}
}

// mountSecretsOnly mounts the secrets seam under test and fails on mount
// error, so each test starts from a successfully mounted mux.
func mountSecretsOnly(t *testing.T, deps CodeHardcodedSecretsDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeHardcodedSecrets(mux, deps); err != nil {
		t.Fatalf("MountCodeHardcodedSecrets() error = %v", err)
	}
	return mux
}

// TestMountCodeHardcodedSecretsRegistersOnlySecrets proves the seam mounts
// exactly one route: secrets/investigate serves through it while sibling
// code-family routes stay unregistered (404) on the same mux.
func TestMountCodeHardcodedSecretsRegistersOnlySecrets(t *testing.T) {
	t.Parallel()

	mux := mountSecretsOnly(t, CodeHardcodedSecretsDeps{
		Content: &hardcodedSecretsMountStore{
			rows:   secretsMountSentinelRows(),
			source: HardcodedSecretReadSideTable,
		},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/security/secrets/investigate",
		`{"repo_id":"repo-1"}`, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("secrets status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/structure/inventory",
		"/api/v0/code/topics/investigate",
		"/api/v0/code/flow/cfg-summary",
		"/api/v0/code/search",
	} {
		otherRec := serveMountedRequest(t, mux, other, `{"repo_id":"repo-1"}`, querycontract.EnvelopeMIMEType)
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s",
				other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountCodeHardcodedSecretsNilMuxRegistersNothing proves a nil mux is a
// mount error, so callers cannot silently run with no route registered.
func TestMountCodeHardcodedSecretsNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountCodeHardcodedSecrets(nil, CodeHardcodedSecretsDeps{
		Content: &hardcodedSecretsMountStore{source: HardcodedSecretReadSideTable},
		Profile: ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountCodeHardcodedSecrets(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeHardcodedSecretsEmptyProfileServes200Not501 proves the mount
// defaults an empty Profile to production: the request serves 200 with the
// hardcoded-secrets capability instead of failing the profile gate.
func TestMountCodeHardcodedSecretsEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountSecretsOnly(t, CodeHardcodedSecretsDeps{
		Content: &hardcodedSecretsMountStore{
			rows:   secretsMountSentinelRows(),
			source: HardcodedSecretReadSideTable,
		},
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/security/secrets/investigate",
		`{"repo_id":"repo-1"}`, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; body = %s", err, rec.Body.String())
	}
	if env.Truth == nil || env.Truth.Capability != hardcodedSecretCapability {
		t.Fatalf("truth = %#v, want the hardcoded-secrets capability", env.Truth)
	}
	if env.Truth.Profile != ProfileProduction {
		t.Fatalf("truth profile = %q, want %q (empty deps profile must default to production)",
			env.Truth.Profile, ProfileProduction)
	}
}

// TestMountCodeHardcodedSecretsExplicitProfilePassesThrough proves the mount
// leaves a non-empty Profile alone: it reaches the handler's own
// normalization and labels the truth envelope unchanged.
func TestMountCodeHardcodedSecretsExplicitProfilePassesThrough(t *testing.T) {
	t.Parallel()

	mux := mountSecretsOnly(t, CodeHardcodedSecretsDeps{
		Content: &hardcodedSecretsMountStore{
			rows:   secretsMountSentinelRows(),
			source: HardcodedSecretReadSideTable,
		},
		Profile: ProfileLocalAuthoritative,
	})

	rec := serveMountedRequest(t, mux, "/api/v0/code/security/secrets/investigate",
		`{"repo_id":"repo-1"}`, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var env ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; body = %s", err, rec.Body.String())
	}
	if env.Truth == nil || env.Truth.Profile != ProfileLocalAuthoritative {
		t.Fatalf("truth = %#v, want profile %q (mount must not rewrite it)",
			env.Truth, ProfileLocalAuthoritative)
	}
}

// secretsParityCase is one byte-parity comparison between the seam mount and
// a direct CodeHandler.Mount serving the same secrets request.
type secretsParityCase struct {
	name    string
	profile QueryProfile
	body    string
	accept  string
	store   func() ContentStore
	wantNil bool
}

// TestMountCodeHardcodedSecretsMatchesDirectMountByteParity proves the seam
// is a pure routing seam: for every wire shape (side-table and legacy-scan
// 200s, plain-only fallback, fixed-500 store error with no backend leak,
// nil-store 503) the seam body is byte-identical to a direct
// CodeHandler.Mount serving the same request.
func TestMountCodeHardcodedSecretsMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("secrets parity probe: backend exploded")
	newSourceStore := func(source HardcodedSecretReadSource, err error) func() ContentStore {
		return func() ContentStore {
			return &hardcodedSecretsMountStore{
				rows: secretsMountSentinelRows(), source: source, err: err,
			}
		}
	}
	cases := []secretsParityCase{
		{
			name: "side-table/success/envelope", profile: ProfileLocalAuthoritative,
			body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			store: newSourceStore(HardcodedSecretReadSideTable, nil),
		},
		{
			name: "side-table/success/plain", profile: ProfileLocalAuthoritative,
			body:  `{"repo_id":"repo-1"}`,
			store: newSourceStore(HardcodedSecretReadSideTable, nil),
		},
		{
			name: "legacy-scan/success/envelope", profile: ProfileLocalAuthoritative,
			body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			store: newSourceStore(HardcodedSecretReadLegacyScan, nil),
		},
		{
			name: "legacy-scan/success/plain", profile: ProfileLocalAuthoritative,
			body:  `{"repo_id":"repo-1"}`,
			store: newSourceStore(HardcodedSecretReadLegacyScan, nil),
		},
		{
			name: "plain-only-store/success/envelope", profile: ProfileLocalAuthoritative,
			body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			store: func() ContentStore {
				return &hardcodedSecretsPlainOnlyMountStore{rows: secretsMountSentinelRows()}
			},
		},
		{
			name: "store-error/envelope", profile: ProfileLocalAuthoritative,
			body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			store: newSourceStore(HardcodedSecretReadSideTable, storeErr),
		},
		{
			name: "store-error/plain", profile: ProfileLocalAuthoritative,
			body:  `{"repo_id":"repo-1"}`,
			store: newSourceStore(HardcodedSecretReadSideTable, storeErr),
		},
		{
			name: "nil-store/envelope", profile: ProfileLocalAuthoritative,
			body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType,
			wantNil: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantStore, gotStore ContentStore
			if !tc.wantNil {
				wantStore = tc.store()
				gotStore = tc.store()
			}

			wantMux := http.NewServeMux()
			(&CodeHandler{Content: wantStore, Profile: tc.profile}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux,
				"/api/v0/code/security/secrets/investigate", tc.body, tc.accept)

			gotMux := mountSecretsOnly(t, CodeHardcodedSecretsDeps{Content: gotStore, Profile: tc.profile})
			got := serveMountedRequest(t, gotMux,
				"/api/v0/code/security/secrets/investigate", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s",
					want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch {
			case strings.HasPrefix(tc.name, "side-table/") || strings.HasPrefix(tc.name, "plain-only"):
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), `"side_table"`) {
					t.Errorf("body = %s, want the side_table read_path label", got.Body.String())
				}
				if strings.Contains(got.Body.String(), "not published ready") {
					t.Errorf("body = %s, want no legacy limitation on the side-table path", got.Body.String())
				}
			case strings.HasPrefix(tc.name, "legacy-scan/"):
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), `"legacy_scan"`) {
					t.Errorf("body = %s, want the legacy_scan read_path label", got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "not published ready") {
					t.Errorf("body = %s, want the not-published-ready limitation", got.Body.String())
				}
			case strings.HasPrefix(tc.name, "store-error/"):
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), hardcodedSecretFailedMessage) {
					t.Errorf("body = %s, want the fixed %q", got.Body.String(), hardcodedSecretFailedMessage)
				}
				if strings.Contains(got.Body.String(), "backend exploded") {
					t.Errorf("body leaks the backend error: %s", got.Body.String())
				}
			case strings.HasPrefix(tc.name, "nil-store/"):
				if got.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), errHardcodedSecretBackendUnavailable.Error()) {
					t.Errorf("body = %s, want the fixed %q", got.Body.String(),
						errHardcodedSecretBackendUnavailable.Error())
				}
			}
		})
	}
}

// TestMountCodeHardcodedSecretsRedactionCanary proves the security bar: no
// secret-shaped sentinel ever appears in a response body, on success or on
// error paths, in either negotiated shape. Every success body must carry
// the redaction marker instead.
func TestMountCodeHardcodedSecretsRedactionCanary(t *testing.T) {
	t.Parallel()

	sentinels := []string{
		secretsMountSentinelAWS,
		secretsMountSentinelToken,
		secretsMountSentinelPassword,
	}
	newStore := func(err error) ContentStore {
		return &hardcodedSecretsMountStore{
			rows: secretsMountSentinelRows(), source: HardcodedSecretReadSideTable, err: err,
		}
	}
	cases := []struct {
		name   string
		body   string
		accept string
		store  func() ContentStore
	}{
		{name: "success/envelope", body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType, store: func() ContentStore { return newStore(nil) }},
		{name: "success/plain", body: `{"repo_id":"repo-1"}`, store: func() ContentStore { return newStore(nil) }},
		{name: "legacy/envelope", body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType, store: func() ContentStore {
			return &hardcodedSecretsMountStore{rows: secretsMountSentinelRows(), source: HardcodedSecretReadLegacyScan}
		}},
		{name: "store-error/envelope", body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType, store: func() ContentStore {
			return newStore(errors.New("canary probe: backend exploded"))
		}},
		{name: "store-error/plain", body: `{"repo_id":"repo-1"}`, store: func() ContentStore {
			return newStore(errors.New("canary probe: backend exploded"))
		}},
		{name: "nil-store/envelope", body: `{"repo_id":"repo-1"}`, accept: querycontract.EnvelopeMIMEType, store: func() ContentStore { return nil }},
		{name: "bad-kind/envelope", body: `{"repo_id":"repo-1","finding_kinds":["no_such_kind"]}`, accept: querycontract.EnvelopeMIMEType, store: func() ContentStore { return newStore(nil) }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mux := mountSecretsOnly(t, CodeHardcodedSecretsDeps{
				Content: tc.store(), Profile: ProfileLocalAuthoritative,
			})
			rec := serveMountedRequest(t, mux,
				"/api/v0/code/security/secrets/investigate", tc.body, tc.accept)
			body := rec.Body.String()
			for _, sentinel := range sentinels {
				if strings.Contains(body, sentinel) {
					t.Errorf("%s: body leaks sentinel %q: %s", tc.name, sentinel, body)
				}
			}
			if strings.HasPrefix(tc.name, "success/") || strings.HasPrefix(tc.name, "legacy/") {
				if rec.Code != http.StatusOK {
					t.Fatalf("%s: status = %d, want 200; body = %s", tc.name, rec.Code, body)
				}
				if !strings.Contains(body, "[REDACTED]") {
					t.Errorf("%s: body = %s, want the redaction marker", tc.name, body)
				}
			}
		})
	}
}
