// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type recordingIAMBroadGrantWriter struct {
	events            []string
	writeCalls        int
	writtenRows       []map[string]any
	writeEvidence     string
	writeGens         []string
	retractCalls      int
	retractScopeCalls int
	retractGens       []string
	writeErr          error
}

func (w *recordingIAMBroadGrantWriter) WriteIAMBroadGrants(_ context.Context, rows []map[string]any, _, genID, evidence string) error {
	w.events = append(w.events, "write")
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeEvidence = evidence
	w.writeGens = append(w.writeGens, genID)
	return w.writeErr
}

func (w *recordingIAMBroadGrantWriter) RetractIAMBroadGrants(_ context.Context, _ []string, genID, evidence string) error {
	w.events = append(w.events, "retract")
	w.retractCalls++
	w.writeEvidence = evidence
	w.retractGens = append(w.retractGens, genID)
	return nil
}

func (w *recordingIAMBroadGrantWriter) RetractScopeIAMBroadGrants(_ context.Context, _ []string, genID, evidence string) error {
	w.events = append(w.events, "retract_scope")
	w.retractScopeCalls++
	w.writeEvidence = evidence
	w.retractGens = append(w.retractGens, genID)
	return nil
}

func broadPrincipalResource(factID, acct, arn, resType, name string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":    acct,
			"region":        "global",
			"resource_type": resType,
			"resource_id":   arn,
			"arn":           arn,
			"name":          name,
		},
	}
}

func broadPermEnvelope(factID, acct, principalARN, effect, policySource string, actions, resources []string, extras ...func(map[string]any)) facts.Envelope {
	payload := map[string]any{
		"account_id":    acct,
		"region":        "global",
		"principal_arn": principalARN,
		"effect":        effect,
		"policy_source": policySource,
		"actions":       actions,
		"resources":     resources,
	}
	for _, fn := range extras {
		fn(payload)
	}
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.AWSIAMPermissionFactKind,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	}
}

func TestExtractIAMBroadGrantRowsPositiveAndNegativeCases(t *testing.T) {
	t.Parallel()

	const (
		acct      = "111122223333"
		roleS3    = "arn:aws:iam::111122223333:role/s3-role"
		roleAdmin = "arn:aws:iam::111122223333:role/admin-role"
		roleSSM   = "arn:aws:iam::111122223333:role/ssm-managed-role"
		roleExact = "arn:aws:iam::111122223333:role/exact-role"
		roleDeny  = "arn:aws:iam::111122223333:role/denied-role"
		roleNeg   = "arn:aws:iam::111122223333:role/negated-role"
	)

	resources := []facts.Envelope{
		broadPrincipalResource("res-1", acct, roleS3, "aws_iam_role", "s3-role"),
		broadPrincipalResource("res-2", acct, roleAdmin, "aws_iam_role", "admin-role"),
		broadPrincipalResource("res-3", acct, roleSSM, "aws_iam_role", "ssm-managed-role"),
		broadPrincipalResource("res-4", acct, roleExact, "aws_iam_role", "exact-role"),
		broadPrincipalResource("res-5", acct, roleDeny, "aws_iam_role", "denied-role"),
		broadPrincipalResource("res-6", acct, roleNeg, "aws_iam_role", "negated-role"),
	}

	perms := []facts.Envelope{
		// s3:* on * with condition key (never condition value)
		broadPermEnvelope("p-s3", acct, roleS3, "Allow", "inline", []string{"s3:*"}, []string{"*"}, func(p map[string]any) {
			p["has_conditions"] = true
			p["condition_keys"] = []string{"aws:SourceVpce"}
		}),
		// *:* on * full admin
		broadPermEnvelope("p-admin", acct, roleAdmin, "Allow", "inline", []string{"*:*"}, []string{"*"}),
		// Expanded AWS managed policy (AmazonEC2RoleforSSM): ssm:GetParameters & s3:* on *
		broadPermEnvelope("p-ssm-1", acct, roleSSM, "Allow", "attached_managed", []string{"ssm:getparameters", "s3:*"}, []string{"*"}, func(p map[string]any) {
			p["policy_arn"] = "arn:aws:iam::aws:policy/service-role/AmazonEC2RoleforSSM"
			p["policy_name"] = "AmazonEC2RoleforSSM"
		}),
		// Exact non-wildcard grant MUST NOT emit CAN_PERFORM_BROAD (stays on CAN_PERFORM only)
		broadPermEnvelope("p-exact", acct, roleExact, "Allow", "inline", []string{"s3:getobject"}, []string{"arn:aws:s3:::exact-bucket"}),
		// Explicit unconditioned Deny shadows broad Allow
		broadPermEnvelope("p-allow-shadowed", acct, roleDeny, "Allow", "inline", []string{"secretsmanager:*"}, []string{"*"}),
		broadPermEnvelope("p-deny-shadowed", acct, roleDeny, "Deny", "inline", []string{"secretsmanager:*"}, []string{"*"}),
		// NotAction & NotResource
		broadPermEnvelope("p-notaction", acct, roleNeg, "Allow", "inline", nil, []string{"*"}, func(p map[string]any) {
			p["not_actions"] = []string{"iam:*"}
		}),
		// Unscanned principal must never fabricate node/edge
		broadPermEnvelope("p-unscanned", acct, "arn:aws:iam::111122223333:role/missing", "Allow", "inline", []string{"iam:*"}, []string{"*"}),
	}

	rows, _, err := ExtractIAMBroadGrantRows("scope-1", resources, perms)
	if err != nil {
		t.Fatalf("ExtractIAMBroadGrantRows error = %v", err)
	}

	byPrincipalService := map[string]map[string]any{}
	exactUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleExact)
	deniedUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleDeny)
	for _, row := range rows {
		if row["principal_uid"] == exactUID {
			t.Fatalf("exact-ARN non-wildcard policy must emit 0 CAN_PERFORM_BROAD rows, got %+v", row)
		}
		if row["principal_uid"] == deniedUID {
			t.Fatalf("explicitly denied grant must emit 0 CAN_PERFORM_BROAD rows, got %+v", row)
		}
		key := row["principal_uid"].(string) + "|" + row["scope_kind"].(string) + "|" + row["service"].(string)
		byPrincipalService[key] = row
	}

	s3Key := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleS3) + "|" + scopeKindServiceWildcard + "|s3"
	s3Row, ok := byPrincipalService[s3Key]
	if !ok {
		t.Fatalf("missing s3:* broad grant row in %+v", byPrincipalService)
	}
	if s3Row["wildcard_tier"] != wildcardTierServiceFull || s3Row["conditioned"] != true || !slices.Equal(s3Row["condition_keys"].([]string), []string{"aws:SourceVpce"}) {
		t.Fatalf("unexpected s3:* row: %+v", s3Row)
	}

	adminKey := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleAdmin) + "|" + scopeKindAdminWildcard + "|*"
	if adminRow, ok := byPrincipalService[adminKey]; !ok || adminRow["wildcard_tier"] != wildcardTierFullAdmin {
		t.Fatalf("unexpected *:* admin row: %+v", adminRow)
	}

	ssmKey := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleSSM) + "|" + scopeKindResourceWildcard + "|ssm"
	if ssmRow, ok := byPrincipalService[ssmKey]; !ok || ssmRow["wildcard_tier"] != wildcardTierResourceWildcard || !slices.Contains(ssmRow["grant_sources"].([]string), "attached_managed") {
		t.Fatalf("unexpected AmazonEC2RoleforSSM ssm:GetParameters row: %+v", ssmRow)
	}

	negKey := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleNeg) + "|" + scopeKindNotAction + "|*"
	if negRow, ok := byPrincipalService[negKey]; !ok || negRow["wildcard_tier"] != wildcardTierNegatedSelector {
		t.Fatalf("unexpected NotAction row: %+v", negRow)
	}

	// Permutation invariance: reversing resource/permission order yields identical rows.
	revPerms := slices.Clone(perms)
	slices.Reverse(revPerms)
	revRows, _, err := ExtractIAMBroadGrantRows("scope-1", resources, revPerms)
	if err != nil {
		t.Fatalf("reversed ExtractIAMBroadGrantRows error = %v", err)
	}
	if len(revRows) != len(rows) {
		t.Fatalf("permutation row count mismatch: %d vs %d", len(revRows), len(rows))
	}
	for i := range rows {
		if rows[i]["uid"] != revRows[i]["uid"] ||
			rows[i]["principal_uid"] != revRows[i]["principal_uid"] ||
			!slices.Equal(rows[i]["actions"].([]string), revRows[i]["actions"].([]string)) {
			t.Fatalf("permutation row %d mismatch:\nforward=%+v\nreversed=%+v", i, rows[i], revRows[i])
		}
	}
}

func TestExtractIAMBroadGrantNotResourceAndActionWildcard(t *testing.T) {
	t.Parallel()

	const (
		acct = "111122223333"
		role = "arn:aws:iam::111122223333:role/notres-role"
	)
	resources := []facts.Envelope{broadPrincipalResource("r1", acct, role, "aws_iam_role", "notres-role")}
	perms := []facts.Envelope{
		broadPermEnvelope("p1", acct, role, "Allow", "inline", []string{"s3:get*"}, []string{"*"}),
		broadPermEnvelope("p2", acct, role, "Allow", "inline", []string{"kms:decrypt"}, nil, func(p map[string]any) {
			p["not_resources"] = []string{"arn:aws:kms:us-east-1:111122223333:key/protected"}
		}),
	}
	rows, _, err := ExtractIAMBroadGrantRows("scope-1", resources, perms)
	if err != nil {
		t.Fatalf("ExtractIAMBroadGrantRows error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 broad rows (action_wildcard + not_resource), got %+v", rows)
	}
	var sawActionWild, sawNotRes bool
	for _, r := range rows {
		if r["scope_kind"] == scopeKindServiceWildcard && r["wildcard_tier"] == wildcardTierActionWildcard {
			sawActionWild = true
		}
		if r["scope_kind"] == scopeKindNotResource && r["wildcard_tier"] == wildcardTierNegatedSelector {
			sawNotRes = true
		}
	}
	if !sawActionWild || !sawNotRes {
		t.Fatalf("missing action_wildcard (%v) or not_resource (%v) in %+v", sawActionWild, sawNotRes, rows)
	}
}

func TestIAMCanPerformHandlerPhase2WaitDeferCommitsBroadGrants(t *testing.T) {
	t.Parallel()

	broadPerm := broadPermEnvelope("p-broad", crossScopeAccount, crossScopeRoleARN, "Allow", "attached_managed", []string{"kms:*"}, []string{"*"})
	broadPerm.Payload["region"] = "us-east-1"

	broadWriter := &recordingIAMBroadGrantWriter{}
	canWriter := &recordingIAMCanPerformWriter{}
	ledger := newMemoryWaitLedger()
	clock := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

	handler := IAMCanPerformMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			crossScopeRoleFact(),
			crossScopePermission([]string{"s3:putobject"}, []string{crossScopeBucket}),
			broadPerm,
		}},
		Writer:               canWriter,
		BroadGrantWriter:     broadWriter,
		ReadinessLookup:      allKeyspacesReady(),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		CrossScopeTargets: &fakeCrossScopeTargets{
			snapshot: CrossScopeTargetSnapshot{
				Scopes: []CrossScopeTargetScope{{
					ScopeID: crossScopeS3Scope, ActiveGenerationID: "s3-gen-1", GenerationActive: true, NodesCommitted: false,
				}},
				Resources: map[string][]facts.Envelope{
					crossScopeS3Scope: {crossScopeBucketFact(crossScopeBucket)},
				},
			},
		},
		ReadinessWaits:   ledger,
		ReadinessMaxWait: 10 * time.Minute,
		Now:              func() time.Time { return clock },
	}

	intent := crossScopeIntent()
	intent.CycleStartedAt = clock
	_, err := handler.Handle(context.Background(), intent)
	if err == nil || !reducercontract.IsRetryable(err) {
		t.Fatalf("expected retryable WaitDefer error when cross-scope S3 bucket is uncommitted, got %v", err)
	}
	if broadWriter.retractCalls != 1 || broadWriter.writeCalls != 1 || len(broadWriter.writtenRows) != 1 {
		t.Fatalf("Phase 1 deferral (WaitDefer) must STILL commit Phase 2 broad grants inside decision.Commit; got retract=%d write=%d rows=%+v",
			broadWriter.retractCalls, broadWriter.writeCalls, broadWriter.writtenRows)
	}
	if !slices.Equal(broadWriter.events, []string{"write", "retract"}) {
		t.Fatalf("Phase 2 broad grant commit order = %v, want [write retract]", broadWriter.events)
	}
	if broadWriter.writeEvidence != IAMBroadGrantEvidenceSource {
		t.Fatalf("Phase 2 evidence = %q, want %q", broadWriter.writeEvidence, IAMBroadGrantEvidenceSource)
	}

	// Subsequent empty generation retracts stale broad grants even with zero new rows.
	emptyWriter := &recordingIAMBroadGrantWriter{}
	handler.BroadGrantWriter = emptyWriter
	handler.FactLoader = &stubFactLoader{envelopes: nil}
	handler.CrossScopeTargets = nil
	if _, err := handler.Handle(context.Background(), iamCanPerformIntent()); err != nil {
		t.Fatalf("empty gen Handle() error = %v", err)
	}
	if emptyWriter.retractCalls != 1 || emptyWriter.writeCalls != 0 {
		t.Fatalf("expected retract=1 write=0 on empty gen-2, got (%d, %d)", emptyWriter.retractCalls, emptyWriter.writeCalls)
	}
	if !slices.Equal(emptyWriter.events, []string{"retract"}) {
		t.Fatalf("empty gen events = %v, want [retract]", emptyWriter.events)
	}

	// Write failure must abort BEFORE calling RetractIAMBroadGrants so prior-gen visibility stays intact.
	failWriter := &recordingIAMBroadGrantWriter{writeErr: errors.New("neo4j write transient failure")}
	if err := commitIAMBroadGrants(
		context.Background(),
		failWriter,
		func(context.Context, string, string) (bool, error) { return true, nil },
		iamCanPerformIntent(),
		[]facts.Envelope{broadPrincipalResource("r-1", crossScopeAccount, crossScopeRoleARN, "aws_iam_role", "role")},
		[]facts.Envelope{broadPerm},
		false,
	); err == nil {
		t.Fatal("expected error when WriteIAMBroadGrants fails")
	}
	if failWriter.retractCalls != 0 {
		t.Fatalf("retractCalls = %d after write error, want 0 (zero visibility gap)", failWriter.retractCalls)
	}
}

func TestCommitIAMBroadGrantsSameGenRecommitRetractsBeforeWrite(t *testing.T) {
	t.Parallel()

	broadPerm := broadPermEnvelope("p-broad", crossScopeAccount, crossScopeRoleARN, "Allow", "inline", []string{"s3:*"}, []string{"*"})
	w := &recordingIAMBroadGrantWriter{}
	if err := commitIAMBroadGrants(
		context.Background(),
		w,
		func(context.Context, string, string) (bool, error) { return false, nil },
		iamCanPerformIntent(),
		[]facts.Envelope{broadPrincipalResource("r-1", crossScopeAccount, crossScopeRoleARN, "aws_iam_role", "role")},
		[]facts.Envelope{broadPerm},
		true,
	); err != nil {
		t.Fatalf("commitIAMBroadGrants(recommit=true) error = %v", err)
	}
	if !slices.Equal(w.events, []string{"retract_scope", "write"}) {
		t.Fatalf("recommit broad grant order = %v, want [retract_scope write] so same-gen stale edges/nodes retract before writing shrunk set", w.events)
	}

	// Completion wake in same generation also runs scope-wide retract before write even with recommit=false and no prior generation.
	wakeIntent := iamCanPerformIntent()
	wakeIntent.RequeueReason = "completion_wake"
	wWake := &recordingIAMBroadGrantWriter{}
	if err := commitIAMBroadGrants(
		context.Background(),
		wWake,
		func(context.Context, string, string) (bool, error) { return false, nil },
		wakeIntent,
		[]facts.Envelope{broadPrincipalResource("r-1", crossScopeAccount, crossScopeRoleARN, "aws_iam_role", "role")},
		nil,
		false,
	); err != nil {
		t.Fatalf("commitIAMBroadGrants(completion_wake) error = %v", err)
	}
	if !slices.Equal(wWake.events, []string{"retract_scope"}) {
		t.Fatalf("completion_wake empty shrink order = %v, want [retract_scope]", wWake.events)
	}
}

func TestExtractIAMBroadGrantEmptyResourcesAndDenyNotResources(t *testing.T) {
	t.Parallel()

	const (
		acct         = "111122223333"
		roleEmptyRes = "arn:aws:iam::111122223333:role/empty-res-role"
		roleDenyNR   = "arn:aws:iam::111122223333:role/deny-notres-role"
	)
	resources := []facts.Envelope{
		broadPrincipalResource("r-empty", acct, roleEmptyRes, "aws_iam_role", "empty-res-role"),
		broadPrincipalResource("r-dnr", acct, roleDenyNR, "aws_iam_role", "deny-notres-role"),
	}
	perms := []facts.Envelope{
		// Empty Resources + IsWildcardResource=false must NOT fabricate Resource: ["*"].
		broadPermEnvelope("p-empty-res", acct, roleEmptyRes, "Allow", "inline", []string{"s3:*"}, nil, func(p map[string]any) {
			p["is_wildcard_resource"] = false
		}),
		broadPermEnvelope("p-empty-res-notact", acct, roleEmptyRes, "Allow", "inline", nil, nil, func(p map[string]any) {
			p["not_actions"] = []string{"iam:*"}
			p["is_wildcard_resource"] = false
		}),
		// Allow on public/* + protected/sub/* alongside Deny with NotResources: [protected/*].
		broadPermEnvelope("p-allow-public", acct, roleDenyNR, "Allow", "inline", []string{"s3:*"}, []string{"arn:aws:s3:::public/*"}),
		broadPermEnvelope("p-allow-protected", acct, roleDenyNR, "Allow", "inline", []string{"s3:*"}, []string{"arn:aws:s3:::protected/sub/*"}),
		broadPermEnvelope("p-deny-notres", acct, roleDenyNR, "Deny", "inline", []string{"*"}, nil, func(p map[string]any) {
			p["not_resources"] = []string{"arn:aws:s3:::protected/*"}
		}),
	}

	rows, _, err := ExtractIAMBroadGrantRows("scope-1", resources, perms)
	if err != nil {
		t.Fatalf("ExtractIAMBroadGrantRows error = %v", err)
	}

	emptyUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleEmptyRes)
	denyNRUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleDenyNR)

	var kept []string
	for _, r := range rows {
		if r["principal_uid"] == emptyUID {
			t.Fatalf("empty Resources with IsWildcardResource=false must NOT fabricate Resource:[*], got %+v", r)
		}
		if r["principal_uid"] == denyNRUID {
			kept = append(kept, r["resource_pattern"].(string))
		}
	}
	if !slices.Equal(kept, []string{"arn:aws:s3:::protected/sub/*"}) {
		t.Fatalf("Deny.NotResources kept resource patterns = %v, want ONLY [arn:aws:s3:::protected/sub/*] (public/* must be denied)", kept)
	}
}

func TestCommitIAMBroadGrantsRetryAndReopenRunSameGenRefresh(t *testing.T) {
	logBuf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	})

	broadPerm := broadPermEnvelope("p-broad", crossScopeAccount, crossScopeRoleARN, "Allow", "inline", []string{"s3:*"}, []string{"*"})
	roleRes := broadPrincipalResource("r-1", crossScopeAccount, crossScopeRoleARN, "aws_iam_role", "role")
	firstGen := func(context.Context, string, string) (bool, error) { return false, nil }

	cases := []struct {
		name               string
		attempt            int
		requeueReason      string
		perms              []facts.Envelope
		wantCanRetracts    int
		wantBroadEvents    []string
		wantSkipRetractLog string
		wantSameGenLog     string
	}{
		{
			name:               "first attempt first gen skips retract",
			attempt:            1,
			requeueReason:      "",
			perms:              []facts.Envelope{broadPerm},
			wantCanRetracts:    0,
			wantBroadEvents:    []string{"write"},
			wantSkipRetractLog: "skip_retract=true",
			wantSameGenLog:     "same_gen_refresh=false",
		},
		{
			name:               "attempt 2 without requeue reason runs scope-wide retract before write",
			attempt:            2,
			requeueReason:      "",
			perms:              []facts.Envelope{broadPerm},
			wantCanRetracts:    1,
			wantBroadEvents:    []string{"retract_scope", "write"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "attempt 2 retry_backoff runs scope-wide retract before write",
			attempt:            2,
			requeueReason:      string(telemetry.RequeueReasonRetryBackoff),
			perms:              []facts.Envelope{broadPerm},
			wantCanRetracts:    1,
			wantBroadEvents:    []string{"retract_scope", "write"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "first-gen cross_scope_replay runs scope-wide retract before write",
			attempt:            1,
			requeueReason:      string(telemetry.RequeueReasonCrossScopeReplay),
			perms:              []facts.Envelope{broadPerm},
			wantCanRetracts:    1,
			wantBroadEvents:    []string{"retract_scope", "write"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
		{
			name:               "first-gen admin_reopen runs scope-wide retract before write on empty shrink",
			attempt:            1,
			requeueReason:      string(telemetry.RequeueReasonAdminReopen),
			perms:              nil,
			wantCanRetracts:    1,
			wantBroadEvents:    []string{"retract_scope"},
			wantSkipRetractLog: "skip_retract=false",
			wantSameGenLog:     "same_gen_refresh=true",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logBuf.Reset()
			canWriter := &recordingIAMCanPerformWriter{}
			broadWriter := &recordingIAMBroadGrantWriter{}
			envs := append([]facts.Envelope{crossScopeRoleFact()}, tc.perms...)
			handler := IAMCanPerformMaterializationHandler{
				FactLoader:           &stubFactLoader{envelopes: envs},
				Writer:               canWriter,
				BroadGrantWriter:     broadWriter,
				ReadinessLookup:      allKeyspacesReady(),
				PriorGenerationCheck: firstGen,
			}
			intent := iamCanPerformIntent()
			intent.AttemptCount = tc.attempt
			intent.RequeueReason = tc.requeueReason
			if _, err := handler.Handle(context.Background(), intent); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if canWriter.retractCalls != tc.wantCanRetracts {
				t.Fatalf("CAN_PERFORM retractCalls = %d, want %d", canWriter.retractCalls, tc.wantCanRetracts)
			}
			if !slices.Equal(broadWriter.events, tc.wantBroadEvents) {
				t.Fatalf("handler broadWriter events = %v, want %v", broadWriter.events, tc.wantBroadEvents)
			}
			logged := logBuf.String()
			if !strings.Contains(logged, tc.wantSkipRetractLog) || !strings.Contains(logged, tc.wantSameGenLog) {
				t.Fatalf("handler logs missing (%s, %s):\n%s", tc.wantSkipRetractLog, tc.wantSameGenLog, logged)
			}

			logBuf.Reset()
			directWriter := &recordingIAMBroadGrantWriter{}
			if err := commitIAMBroadGrants(
				context.Background(),
				directWriter,
				firstGen,
				intent,
				[]facts.Envelope{roleRes},
				tc.perms,
				false,
			); err != nil {
				t.Fatalf("commitIAMBroadGrants() error = %v", err)
			}
			if !slices.Equal(directWriter.events, tc.wantBroadEvents) {
				t.Fatalf("direct broadWriter events = %v, want %v", directWriter.events, tc.wantBroadEvents)
			}
			directLogged := logBuf.String()
			if !strings.Contains(directLogged, tc.wantSkipRetractLog) || !strings.Contains(directLogged, tc.wantSameGenLog) {
				t.Fatalf("direct logs missing (%s, %s):\n%s", tc.wantSkipRetractLog, tc.wantSameGenLog, directLogged)
			}
		})
	}
}

func TestExtractIAMBroadGrantDenyNotResourcesAndNotActionsOverlap(t *testing.T) {
	t.Parallel()

	const (
		acct            = "111122223333"
		roleProdOverlap = "arn:aws:iam::111122223333:role/prod-overlap-role"
		roleActOverlap  = "arn:aws:iam::111122223333:role/action-overlap-role"
		roleSecretDeny  = "arn:aws:iam::111122223333:role/secret-suppressed-role"
		roleNotActDeny  = "arn:aws:iam::111122223333:role/notact-suppressed-role"
	)

	resources := []facts.Envelope{
		broadPrincipalResource("r-1", acct, roleProdOverlap, "aws_iam_role", "prod-overlap-role"),
		broadPrincipalResource("r-2", acct, roleActOverlap, "aws_iam_role", "action-overlap-role"),
		broadPrincipalResource("r-3", acct, roleSecretDeny, "aws_iam_role", "secret-suppressed-role"),
		broadPrincipalResource("r-4", acct, roleNotActDeny, "aws_iam_role", "notact-suppressed-role"),
	}
	perms := []facts.Envelope{
		// Allow prod-* with Deny.NotResources prod-public/* -> prod-public/* stays allowed -> NOT suppressed.
		broadPermEnvelope("p-prod-allow", acct, roleProdOverlap, "Allow", "inline", []string{"s3:GetObject"}, []string{"arn:aws:s3:::prod-*"}),
		broadPermEnvelope("p-prod-deny", acct, roleProdOverlap, "Deny", "inline", []string{"*"}, nil, func(p map[string]any) {
			p["not_resources"] = []string{"arn:aws:s3:::prod-public/*"}
		}),
		// Allow s3:Get* with Deny.NotActions s3:GetObject -> s3:GetObject stays allowed -> NOT suppressed.
		broadPermEnvelope("p-act-allow", acct, roleActOverlap, "Allow", "inline", []string{"s3:Get*"}, []string{"*"}),
		broadPermEnvelope("p-act-deny", acct, roleActOverlap, "Deny", "inline", nil, []string{"*"}, func(p map[string]any) {
			p["not_actions"] = []string{"s3:GetObject"}
		}),
		// Positive suppression: Allow secret-* with Deny.NotResources public/* -> suppressed.
		broadPermEnvelope("p-sec-allow", acct, roleSecretDeny, "Allow", "inline", []string{"s3:*"}, []string{"arn:aws:s3:::secret-*"}),
		broadPermEnvelope("p-sec-deny", acct, roleSecretDeny, "Deny", "inline", []string{"*"}, nil, func(p map[string]any) {
			p["not_resources"] = []string{"arn:aws:s3:::public/*"}
		}),
		// Positive suppression: Allow s3:Put* on secret-* with Deny.NotActions s3:GetObject -> suppressed.
		broadPermEnvelope("p-na-allow", acct, roleNotActDeny, "Allow", "inline", []string{"s3:Put*"}, []string{"arn:aws:s3:::secret-*"}),
		broadPermEnvelope("p-na-deny", acct, roleNotActDeny, "Deny", "inline", nil, []string{"*"}, func(p map[string]any) {
			p["not_actions"] = []string{"s3:GetObject"}
		}),
	}

	rows, _, err := ExtractIAMBroadGrantRows("scope-1", resources, perms)
	if err != nil {
		t.Fatalf("ExtractIAMBroadGrantRows() error = %v", err)
	}

	byPrincipal := map[string][]map[string]any{}
	for _, r := range rows {
		uid := r["principal_uid"].(string)
		byPrincipal[uid] = append(byPrincipal[uid], r)
	}

	prodUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleProdOverlap)
	if len(byPrincipal[prodUID]) != 1 {
		t.Fatalf("Allow prod-* + Deny.NotResources prod-public/* rows = %d, want 1 (%+v)", len(byPrincipal[prodUID]), byPrincipal[prodUID])
	}
	actUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleActOverlap)
	if len(byPrincipal[actUID]) != 1 {
		t.Fatalf("Allow s3:Get* + Deny.NotActions s3:GetObject rows = %d, want 1 (%+v)", len(byPrincipal[actUID]), byPrincipal[actUID])
	}
	secUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleSecretDeny)
	if len(byPrincipal[secUID]) != 0 {
		t.Fatalf("Allow secret-* + Deny.NotResources public/* must remain suppressed, got %+v", byPrincipal[secUID])
	}
	naUID := cloudjoin.CloudResourceUID(acct, "global", "aws_iam_role", roleNotActDeny)
	if len(byPrincipal[naUID]) != 0 {
		t.Fatalf("Allow s3:Put* + Deny.NotActions s3:GetObject must remain suppressed, got %+v", byPrincipal[naUID])
	}
}
