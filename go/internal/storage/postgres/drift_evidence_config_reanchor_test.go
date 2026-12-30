// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// Re-anchor regression tests for #11052: when a config generation activates
// between the backend-owner resolve and the overlaid config read,
// OverlaidConfig fails closed with *drift.DriftConfigGenerationMismatchError. The
// drift-evidence loaders must re-resolve (re-anchor) boundedly instead of
// failing the whole evidence load on the first race.

const (
	reanchorARN         = "arn:aws:sqs:us-east-1:123456789012:reanchor-queue"
	reanchorStateScope  = "state_snapshot:s3:hash-reanchor"
	reanchorStateGen    = "state-gen-9"
	reanchorStateAddr   = "aws_sqs_queue.reanchor"
	reanchorConfigScope = "repository:infra"
)

// sequencedDriftConfigResolver replays one anchor per resolve call and repeats
// the last anchor once exhausted, so a test pins exactly which generation each
// attempt observes. errs injects per-attempt resolve failures by call index.
type sequencedDriftConfigResolver struct {
	anchors []tfstatebackend.CommitAnchor
	errs    map[int]error
	calls   []string
}

func (s *sequencedDriftConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if err := s.errs[len(s.calls)-1]; err != nil {
		return tfstatebackend.CommitAnchor{}, err
	}
	if i := len(s.calls) - 1; i < len(s.anchors) {
		return s.anchors[i], nil
	}
	return s.anchors[len(s.anchors)-1], nil
}

// stubReanchoringOverlaidConfig fails closed with a generation mismatch for
// every stale anchor generation and serves rows otherwise, mirroring
// TerraformDriftOverlay.LoadDriftConfig's anchor check.
type stubReanchoringOverlaidConfig struct {
	stale   map[string]string // stale anchor generation -> live generation
	rows    map[string]*tfconfigstate.ResourceRow
	failErr error
	calls   []string
}

func (s *stubReanchoringOverlaidConfig) load(
	_ context.Context,
	scopeID string,
	generationID string,
) (tfstate.OverlaidConfig, error) {
	s.calls = append(s.calls, scopeID+"\x00"+generationID)
	if s.failErr != nil {
		return tfstate.OverlaidConfig{}, s.failErr
	}
	if live, ok := s.stale[generationID]; ok {
		return tfstate.OverlaidConfig{}, &drift.DriftConfigGenerationMismatchError{
			ScopeID:          scopeID,
			AnchorGeneration: generationID,
			ActiveGeneration: live,
		}
	}
	return tfstate.NewOverlaidConfig(s.rows, nil, nil), nil
}

func reanchorAnchor(commitID string) tfstatebackend.CommitAnchor {
	return tfstatebackend.CommitAnchor{
		RepoID:      "infra",
		ScopeID:     reanchorConfigScope,
		CommitID:    commitID,
		BackendKind: "s3",
		LocatorHash: "hash-reanchor",
	}
}

// fixtureAWSRuntimeStatePayload renders one state_snapshot resource row's
// payload with the given address, type, and ARN. Twin of the helper in
// aws/drift/evidence_test.go, which package postgres cannot import: the two
// copies must stay identical.
func fixtureAWSRuntimeStatePayload(address, resourceType, arn string) []byte {
	return []byte(`{
		"address":"` + address + `",
		"mode":"managed",
		"type":"` + resourceType + `",
		"name":"runtime",
		"attributes":{"arn":"` + arn + `"}
	}`)
}

func reanchorDriftDB() *fakeExecQueryer {
	return &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{reanchorARN, []byte(`{
			"arn":"` + reanchorARN + `",
			"resource_id":"reanchor-queue",
			"resource_type":"aws_sqs_queue"
		}`)}}},
		{rows: [][]any{{reanchorStateScope, reanchorStateGen, reanchorStateAddr, fixtureAWSRuntimeStatePayload(
			reanchorStateAddr, "aws_sqs_queue", reanchorARN,
		)}}},
	}}
}

func reanchorDeclaredRows() map[string]*tfconfigstate.ResourceRow {
	return map[string]*tfconfigstate.ResourceRow{
		reanchorStateAddr: {Address: reanchorStateAddr, ResourceType: "aws_sqs_queue"},
	}
}

func reanchorTestLogger(logs *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func assertReanchorLogContains(t *testing.T, logs *bytes.Buffer, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("re-anchor log missing %q:\n%s", want, logs.String())
		}
	}
}

func TestAWSRuntimeDriftReanchorRecoversTransientMismatch(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	overlaid := &stubReanchoringOverlaidConfig{
		stale: map[string]string{"gen-old": "gen-new"},
		rows:  reanchorDeclaredRows(),
	}
	resolver := &sequencedDriftConfigResolver{
		anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old"), reanchorAnchor("gen-new")},
	}
	loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             reanchorDriftDB(),
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
		Logger:         reanchorTestLogger(&logs),
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil after re-anchor", err)
	}
	if len(rows) != 1 || rows[0].Config == nil || rows[0].Config.Address != reanchorStateAddr {
		t.Fatalf("rows = %#v, want one row joined to config %q", rows, reanchorStateAddr)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2 (initial + one re-anchor)", got)
	}
	assertReanchorLogContains(t, &logs,
		"re-anchor recovered",
		`"scope_id":"repository:infra"`,
		`"generation_id":"gen-new"`,
		`"reanchor_attempt":1`,
		drift.TerraformDriftOverlayGenerationMismatchFailureClass,
	)
}

func TestAWSRuntimeDriftReanchorRecoversTwoHops(t *testing.T) {
	t.Parallel()

	anchorForScope := func(scopeID, commitID string) tfstatebackend.CommitAnchor {
		a := reanchorAnchor(commitID)
		a.ScopeID = scopeID
		return a
	}
	overlaid := &stubReanchoringOverlaidConfig{
		stale: map[string]string{"gen-1": "gen-2", "gen-2": "gen-3"},
		rows:  reanchorDeclaredRows(),
	}
	// Attempt 1 changes ScopeID while reusing CommitID "gen-1" so short-circuit checks both.
	resolver := &sequencedDriftConfigResolver{anchors: []tfstatebackend.CommitAnchor{
		anchorForScope("repository:infra-a", "gen-1"),
		anchorForScope("repository:infra-b", "gen-1"),
		anchorForScope("repository:infra-b", "gen-3"),
	}}
	loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: reanchorDriftDB(), ConfigResolver: resolver, OverlaidConfig: overlaid.load}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil within two re-anchors", err)
	}
	if len(rows) != 1 || rows[0].Config == nil || len(resolver.calls) != 3 {
		t.Fatalf("rows = %#v calls = %d, want 1 row with config and 3 resolve calls", rows, len(resolver.calls))
	}
}

func TestAWSRuntimeDriftReanchorShortCircuitsIdenticalAnchor(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	overlaid := &stubReanchoringOverlaidConfig{
		stale: map[string]string{"gen-old": "gen-new"},
		rows:  reanchorDeclaredRows(),
	}
	resolver := &sequencedDriftConfigResolver{anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")}}
	loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             reanchorDriftDB(),
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
		Logger:         reanchorTestLogger(&logs),
	}

	_, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err == nil {
		t.Fatal("LoadAWSCloudRuntimeDriftEvidence() error = nil, want generation mismatch")
	}
	var mismatch *drift.DriftConfigGenerationMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("error %T (%v) does not match *drift.DriftConfigGenerationMismatchError", err, err)
	}
	if mismatch.ScopeID != reanchorConfigScope || mismatch.AnchorGeneration != "gen-old" || mismatch.ActiveGeneration != "gen-new" {
		t.Fatalf("mismatch = %+v, want scope %q anchor gen-old active gen-new", mismatch, reanchorConfigScope)
	}
	if !mismatch.Retryable() {
		t.Fatal("mismatch Retryable() = false, want true (never downgraded)")
	}
	if got := mismatch.FailureClass(); got != drift.TerraformDriftOverlayGenerationMismatchFailureClass {
		t.Fatalf("FailureClass() = %q, want %q", got, drift.TerraformDriftOverlayGenerationMismatchFailureClass)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2 (identical re-anchor short-circuits, no third call)", got)
	}
	if got := len(overlaid.calls); got != 2 {
		t.Fatalf("overlaid calls = %d, want 2", got)
	}
	assertReanchorLogContains(t, &logs, "re-anchor retry", "re-anchor persistent mismatch", drift.TerraformDriftOverlayGenerationMismatchFailureClass)
	if !strings.Contains(logs.String(), `"msg":"drift evidence config re-anchor retry"`) || !strings.Contains(strings.Split(logs.String(), "\n")[0], `"reanchor_attempt":1`) {
		t.Fatalf("retry log missing reanchor_attempt=1:\n%s", logs.String())
	}
}

func TestAWSRuntimeDriftReanchorExhaustsBound(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	overlaid := &stubReanchoringOverlaidConfig{
		stale: map[string]string{"gen-1": "gen-2", "gen-2": "gen-3", "gen-3": "gen-4"},
		rows:  reanchorDeclaredRows(),
	}
	resolver := &sequencedDriftConfigResolver{anchors: []tfstatebackend.CommitAnchor{
		reanchorAnchor("gen-1"), reanchorAnchor("gen-2"), reanchorAnchor("gen-3"), reanchorAnchor("gen-4"),
	}}
	loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             reanchorDriftDB(),
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
		Logger:         reanchorTestLogger(&logs),
	}

	_, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err == nil {
		t.Fatal("LoadAWSCloudRuntimeDriftEvidence() error = nil, want generation mismatch after bound")
	}
	var mismatch *drift.DriftConfigGenerationMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("error %T (%v) does not match *drift.DriftConfigGenerationMismatchError", err, err)
	}
	if mismatch.AnchorGeneration != "gen-3" {
		t.Fatalf("mismatch AnchorGeneration = %q, want gen-3 (third attempt's anchor)", mismatch.AnchorGeneration)
	}
	if got := len(resolver.calls); got != 3 {
		t.Fatalf("resolve calls = %d, want 3 (initial + two re-anchors, then stop)", got)
	}
	assertReanchorLogContains(t, &logs,
		"re-anchor exhausted",
		`"anchor_generation_id":"gen-3"`,
		`"active_generation_id":"gen-4"`,
		`"reanchor_attempts":2`,
		drift.TerraformDriftOverlayGenerationMismatchFailureClass,
	)
}

func TestAWSRuntimeDriftReanchorSkipsNonMismatchError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("overlaid config exploded")
	overlaid := &stubReanchoringOverlaidConfig{failErr: sentinel, rows: reanchorDeclaredRows()}
	resolver := &sequencedDriftConfigResolver{
		anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old"), reanchorAnchor("gen-new")},
	}
	loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             reanchorDriftDB(),
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
	}

	_, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want sentinel without retry", err)
	}
	if got := len(resolver.calls); got != 1 {
		t.Fatalf("resolve calls = %d, want 1 (non-mismatch errors never re-anchor)", got)
	}
	if got := len(overlaid.calls); got != 1 {
		t.Fatalf("overlaid calls = %d, want 1", got)
	}
}

func TestAWSRuntimeDriftReanchorOwnerErrorBecomesOwnerIssue(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		resolve   error
		wantKind  cloudruntime.FindingKind
		wantState string
	}{
		{"no owner stays unknown", tfstatebackend.ErrNoConfigRepoOwnsBackend, cloudruntime.FindingKindUnknownCloudResource, cloudruntime.ManagementStatusUnknown},
		{"ambiguous owner stays ambiguous", tfstatebackend.ErrAmbiguousBackendOwner, cloudruntime.FindingKindAmbiguousCloudResource, cloudruntime.ManagementStatusAmbiguous},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			overlaid := &stubReanchoringOverlaidConfig{
				stale: map[string]string{"gen-old": "gen-new"},
				rows:  reanchorDeclaredRows(),
			}
			resolver := &sequencedDriftConfigResolver{
				anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")},
				errs:    map[int]error{1: tc.resolve},
			}
			loader := drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{
				DB:             reanchorDriftDB(),
				ConfigResolver: resolver,
				OverlaidConfig: overlaid.load,
			}

			rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
			if err != nil {
				t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil (owner error maps to ownerIssue)", err)
			}
			if len(rows) != 1 {
				t.Fatalf("len(rows) = %d, want 1", len(rows))
			}
			if rows[0].Config != nil {
				t.Fatalf("row Config = %#v, want nil without a provable owner", rows[0].Config)
			}
			if rows[0].FindingKind != tc.wantKind {
				t.Fatalf("FindingKind = %q, want %q", rows[0].FindingKind, tc.wantKind)
			}
			if rows[0].ManagementStatus != tc.wantState {
				t.Fatalf("ManagementStatus = %q, want %q", rows[0].ManagementStatus, tc.wantState)
			}
		})
	}
}

func TestCloudInventoryReanchorRecoversTransientMismatch(t *testing.T) {
	t.Parallel()

	overlaid := &stubReanchoringOverlaidConfig{
		stale: map[string]string{"gen-old": "gen-new"},
		rows:  reanchorDeclaredRows(),
	}
	resolver := &sequencedDriftConfigResolver{
		anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old"), reanchorAnchor("gen-new")},
	}
	loader := PostgresCloudInventoryEvidenceLoader{
		ConfigResolver: resolver,
		OverlaidConfig: overlaid.load,
	}
	matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
		"key": {ARN: reanchorARN, StateScopeID: reanchorStateScope, Address: reanchorStateAddr},
	}

	got, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
	if err != nil {
		t.Fatalf("loadTerraformConfigByStateScope() error = %v, want nil after re-anchor", err)
	}
	rows, ok := got[reanchorStateScope]
	if !ok || rows[reanchorStateAddr] == nil {
		t.Fatalf("config for %q = %#v, want row at %q", reanchorStateScope, got, reanchorStateAddr)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2 (initial + one re-anchor)", got)
	}
}

func TestCloudInventoryReanchorSkipsOwnerErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		anchors []tfstatebackend.CommitAnchor
		errs    map[int]error
		stale   map[string]string
		want    int
	}{
		{
			name:    "first resolve without owner skips scope",
			anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")},
			errs:    map[int]error{0: tfstatebackend.ErrNoConfigRepoOwnsBackend},
			want:    1,
		},
		{
			name:    "first resolve ambiguous skips scope",
			anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")},
			errs:    map[int]error{0: tfstatebackend.ErrAmbiguousBackendOwner},
			want:    1,
		},
		{
			name:    "re-resolve without owner skips scope",
			anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")},
			errs:    map[int]error{1: tfstatebackend.ErrNoConfigRepoOwnsBackend},
			stale:   map[string]string{"gen-old": "gen-new"},
			want:    2,
		},
		{
			name:    "re-resolve ambiguous skips scope",
			anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")},
			errs:    map[int]error{1: tfstatebackend.ErrAmbiguousBackendOwner},
			stale:   map[string]string{"gen-old": "gen-new"},
			want:    2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			overlaid := &stubReanchoringOverlaidConfig{stale: tc.stale, rows: reanchorDeclaredRows()}
			resolver := &sequencedDriftConfigResolver{anchors: tc.anchors, errs: tc.errs}
			loader := PostgresCloudInventoryEvidenceLoader{
				ConfigResolver: resolver,
				OverlaidConfig: overlaid.load,
			}
			matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
				"key": {ARN: reanchorARN, StateScopeID: reanchorStateScope, Address: reanchorStateAddr},
			}

			got, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
			if err != nil {
				t.Fatalf("loadTerraformConfigByStateScope() error = %v, want nil (owner errors skip)", err)
			}
			if len(got) != 0 {
				t.Fatalf("config = %#v, want empty (scope skipped without a provable owner)", got)
			}
			if len(resolver.calls) != tc.want {
				t.Fatalf("resolve calls = %d, want %d", len(resolver.calls), tc.want)
			}
		})
	}
}

func TestCloudInventoryReanchorPropagatesPersistentMismatch(t *testing.T) {
	t.Parallel()

	overlaid := &stubReanchoringOverlaidConfig{stale: map[string]string{"gen-old": "gen-new"}, rows: reanchorDeclaredRows()}
	resolver := &sequencedDriftConfigResolver{anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old")}}
	loader := PostgresCloudInventoryEvidenceLoader{ConfigResolver: resolver, OverlaidConfig: overlaid.load}
	matches := map[string]reducertfstatecloud.ActiveStateARNMatch{
		"key": {ARN: reanchorARN, StateScopeID: reanchorStateScope, Address: reanchorStateAddr},
	}
	_, err := loader.loadTerraformConfigByStateScope(context.Background(), matches)
	var mismatch *drift.DriftConfigGenerationMismatchError
	if !errors.As(err, &mismatch) || !mismatch.Retryable() {
		t.Fatalf("loadTerraformConfigByStateScope() error = %v, want retryable *drift.DriftConfigGenerationMismatchError", err)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2", got)
	}
}

func TestMultiCloudRuntimeDriftReanchorRecoversTransientMismatch(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{cloud.AWSResourceFactKind, reanchorARN, []byte(`{"arn":"` + reanchorARN + `","resource_type":"aws_sqs_queue"}`)}}},
		{rows: [][]any{{reanchorStateScope, reanchorStateGen, reanchorStateAddr, reanchorARN, fixtureMultiCloudStatePayload(reanchorStateAddr, "aws_sqs_queue", "arn", reanchorARN)}}},
	}}
	overlaid := &stubReanchoringOverlaidConfig{stale: map[string]string{"gen-old": "gen-new"}, rows: reanchorDeclaredRows()}
	resolver := &sequencedDriftConfigResolver{anchors: []tfstatebackend.CommitAnchor{reanchorAnchor("gen-old"), reanchorAnchor("gen-new")}}
	loader := PostgresMultiCloudRuntimeDriftEvidenceLoader{DB: db, ConfigResolver: resolver, OverlaidConfig: overlaid.load}

	rows, err := loader.LoadMultiCloudRuntimeDriftEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadMultiCloudRuntimeDriftEvidence() error = %v, want nil after re-anchor", err)
	}
	if len(rows) != 1 || rows[0].Config == nil || rows[0].Config.Address != reanchorStateAddr {
		t.Fatalf("rows = %#v, want one row joined to config %q", rows, reanchorStateAddr)
	}
	if got := len(resolver.calls); got != 2 {
		t.Fatalf("resolve calls = %d, want 2", got)
	}
}
