// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	schemadecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	"github.com/eshu-hq/eshu/go/internal/scope"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	awsCarryScopeID     = "aws:123456789012:us-east-1"
	awsCarryComponentID = "collector-aws-cloud"
	awsCarryRegion      = "us-east-1"
)

// awsCarryProof drives the #12471 carry-forward on the real commit path:
// the production Carrier and carry.Store read the predecessor, the real
// IngestionStore commits own plus carried rows with the verification writer
// in the commit transaction, and the real projector queue activates each
// generation.
type awsCarryProof struct {
	t        *testing.T
	database *sql.DB
	// dsn and schema let a proof open a second, independent connection onto
	// the same throwaway schema.
	dsn     string
	schema  string
	store   IngestionStore
	carrier *awscarry.Carrier
	reader  *sdkmetric.ManualReader
	clock   time.Time
	// now is the host clock the carrier measures the age bound against.
	// Tests move it with setNow; it is independent of clock, which only
	// orders the generations' ingested_at.
	now time.Time
}

func openAWSCarryProof(t *testing.T) *awsCarryProof {
	t.Helper()
	dsn := ingestionTxLockSplitProofDSN(t)
	database, schema := openIngestionTxLockSplitProofSchema(t, dsn)
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("aws-carry-forward-proof"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	store := NewIngestionStore(SQLDB{DB: database})
	clock := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return clock }
	store.Instruments = inst
	// A fake claim-plane pinner approves every pin so the commit skips the
	// heartbeat path; the writer still runs in the real commit transaction.
	store.ClaimPlane = &ClaimPlaneFence{
		Pinner: &claimFenceFakePinner{}, PinBackoff: time.Microsecond,
		Ticks: func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} },
	}
	carryStore, err := carry.NewStore(SQLDB{DB: database})
	if err != nil {
		t.Fatalf("carry.NewStore() error = %v", err)
	}
	carryStore.Instruments = inst
	proof := &awsCarryProof{
		t: t, database: database, dsn: dsn, schema: schema, store: store, reader: reader, clock: clock, now: clock,
	}
	carrier, err := awscarry.NewCarrier(awscarry.CarrierConfig{
		Store: carryStore, ComponentID: awsCarryComponentID, Instruments: inst,
		MaxAge: awscarry.DefaultMaxAge, Now: func() time.Time { return proof.now },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	proof.carrier = carrier
	return proof
}

// setNow moves the host clock the carry bound is measured against.
func (p *awsCarryProof) setNow(now time.Time) { p.now = now }

func (p *awsCarryProof) item(generationID string) workflow.WorkItem {
	return workflow.WorkItem{
		ScopeID: awsCarryScopeID, GenerationID: generationID,
		CollectorKind: scope.CollectorAWS, CurrentFencingToken: 7,
	}
}

// plan runs the production carry decision for one claim's own facts.
func (p *awsCarryProof) plan(generationID string, own []facts.Envelope) awscarry.Result {
	p.t.Helper()
	result, err := p.carrier.Carry(context.Background(), p.item(generationID), own, nil)
	if err != nil {
		p.t.Fatalf("Carry(%s) error = %v", generationID, err)
	}
	return result
}

// commit commits own plus carried envelopes through the real claimed commit
// path. A nil writer stands for the no-carry path, which commits with no
// generation state.
func (p *awsCarryProof) commit(generationID string, envelopes []facts.Envelope, writer collector.GenerationStateWriter) error {
	p.t.Helper()
	p.clock = p.clock.Add(time.Minute)
	now := p.clock
	if writer == nil {
		writer = func(context.Context, collector.CommitExecutor) error { return nil }
	}
	stream := make(chan facts.Envelope, len(envelopes))
	for _, envelope := range envelopes {
		// An aws_resource the reducer cannot decode never marks its service
		// observed, so a fixture that fails here proves nothing.
		if envelope.FactKind == cloud.AWSResourceFactKind {
			if _, err := schemadecode.DecodeAWSResource(envelope); err != nil {
				p.t.Fatalf("fixture aws_resource %s does not decode: %v", envelope.StableFactKey, err)
			}
		}
		stream <- envelope
	}
	close(stream)
	return p.store.CommitClaimedScopeGenerationWithState(context.Background(),
		workflow.ClaimMutation{
			WorkItemID: "work-" + generationID, ClaimID: "claim-" + generationID,
			FencingToken: 7, OwnerID: "collector-aws", ObservedAt: now, LeaseDuration: time.Minute,
			ScopeID: awsCarryScopeID, SourceRunID: "run-" + generationID, GenerationID: generationID,
		},
		scope.IngestionScope{
			ScopeID: awsCarryScopeID, SourceSystem: "aws", ScopeKind: scope.KindAccount,
			CollectorKind: scope.CollectorAWS, PartitionKey: "123456789012",
		},
		scope.ScopeGeneration{
			GenerationID: generationID, ScopeID: awsCarryScopeID,
			ObservedAt: now, IngestedAt: now,
			Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
			FreshnessHint: "hint-" + generationID,
		},
		stream, nil, writer)
}

// planAndCommit is one production claim: decide, then commit own + carried.
func (p *awsCarryProof) planAndCommit(generationID string, own []facts.Envelope) awscarry.Result {
	p.t.Helper()
	result := p.plan(generationID, own)
	if err := p.commit(generationID, append(slices.Clone(own), result.Facts...), result.StateWriter); err != nil {
		p.t.Fatalf("commit %s error = %v", generationID, err)
	}
	p.project()
	return result
}

// project drains the projector queue the way the projector would, which
// activates the newest committed generation and supersedes the older one.
func (p *awsCarryProof) project() {
	p.t.Helper()
	queue := projectorqueue.NewProjectorQueue(SQLDB{DB: p.database}, "aws-carry-forward-proof", time.Minute)
	for range 10 {
		work, ok, err := queue.Claim(context.Background())
		if err != nil {
			p.t.Fatalf("claim projector work: %v", err)
		}
		if !ok {
			return
		}
		if err := queue.Ack(context.Background(), work, projectorruntime.Result{}); err != nil {
			p.t.Fatalf("ack %s: %v", work.Generation.GenerationID, err)
		}
	}
	p.t.Fatal("projector queue did not drain in 10 claims")
}

// storedRow is one fact_records row as the carry contract compares it.
type storedRow struct {
	FactID, FactKind, StableKey, SchemaVersion, SourceRecordID, Payload string
	ObservedAt                                                          time.Time
	Tombstone                                                           bool
}

// rows reads a generation's fact_records, keyed by (kind, stable key).
func (p *awsCarryProof) rows(generationID string) map[string]storedRow {
	p.t.Helper()
	result, err := p.database.QueryContext(context.Background(), `
SELECT fact_id, fact_kind, stable_fact_key, schema_version, COALESCE(source_record_id, ''),
       payload::text, observed_at, is_tombstone
FROM fact_records WHERE scope_id = $1 AND generation_id = $2`, awsCarryScopeID, generationID)
	if err != nil {
		p.t.Fatalf("read rows for %s: %v", generationID, err)
	}
	defer func() { _ = result.Close() }()
	out := map[string]storedRow{}
	for result.Next() {
		var row storedRow
		if err := result.Scan(&row.FactID, &row.FactKind, &row.StableKey, &row.SchemaVersion,
			&row.SourceRecordID, &row.Payload, &row.ObservedAt, &row.Tombstone); err != nil {
			p.t.Fatalf("scan row: %v", err)
		}
		out[row.FactKind+"/"+row.StableKey] = row
	}
	if err := result.Err(); err != nil {
		p.t.Fatalf("iterate rows: %v", err)
	}
	return out
}

func (p *awsCarryProof) generationExists(generationID string) bool {
	p.t.Helper()
	var n int
	if err := p.database.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM scope_generations WHERE generation_id = $1`, generationID).Scan(&n); err != nil {
		p.t.Fatalf("count generation: %v", err)
	}
	return n > 0
}

func (p *awsCarryProof) marker(generationID string) string {
	p.t.Helper()
	var marker sql.NullString
	if err := p.database.QueryRowContext(context.Background(),
		`SELECT payload->'aws_carry_forward' FROM scope_generations WHERE generation_id = $1`,
		generationID).Scan(&marker); err != nil {
		p.t.Fatalf("read marker: %v", err)
	}
	return marker.String
}

// markerSource reads the first marker's source generation for generationID.
func (p *awsCarryProof) markerSource(generationID string) string {
	p.t.Helper()
	var source sql.NullString
	if err := p.database.QueryRowContext(context.Background(),
		`SELECT payload->'aws_carry_forward'->0->>'source_generation_id' FROM scope_generations WHERE generation_id = $1`,
		generationID).Scan(&source); err != nil {
		p.t.Fatalf("read marker source: %v", err)
	}
	return source.String
}

// reduceFindings runs the production cloud_security_finding handler over the
// committed generation, loading facts from Postgres through the real
// factstore.FactStore, and returns the active finding UIDs passed to each retract.
func (p *awsCarryProof) reduceFindings(generationID string, existing []string) map[string][]string {
	p.t.Helper()
	writer := &retractRecordingWriter{existing: existing}
	handler := finding.Handler{FactLoader: factstore.NewFactStore(SQLDB{DB: p.database}), GraphWriter: writer}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-" + generationID, Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: awsCarryScopeID, GenerationID: generationID,
	}); err != nil {
		p.t.Fatalf("reduce findings for %s: %v", generationID, err)
	}
	return writer.retracts
}

// retractRecordingWriter records each RetractSourceRecords call's active UIDs.
type retractRecordingWriter struct {
	existing []string
	retracts map[string][]string
}

func (w *retractRecordingWriter) WriteCloudSecurityFindings(context.Context, []secfinding.Row, string, string) error {
	return nil
}

func (w *retractRecordingWriter) RetractSourceRecords(
	_ context.Context, _, _ []string, sourceService, _ string, activeUIDs []string,
) error {
	if w.retracts == nil {
		w.retracts = map[string][]string{}
	}
	uids := slices.Clone(activeUIDs)
	sort.Strings(uids)
	w.retracts[sourceService] = uids
	return nil
}

func (w *retractRecordingWriter) ListScopeSourceServices(context.Context, []string, []string) ([]string, error) {
	return slices.Clone(w.existing), nil
}

// awsCarryEnvelope maps one SDK fact exactly as extensionhost.Source does.
func awsCarryEnvelope(generationID string, fact sdkcollector.Fact) facts.Envelope {
	return factenvelope.InternalFromSDKFact(fact, factenvelope.InternalEnvelopeOptions{
		ComponentID: awsCarryComponentID, ScopeID: awsCarryScopeID, GenerationID: generationID,
		CollectorKind: string(scope.CollectorAWS), FencingToken: 7,
	})
}

func awsCarryWarning(t *testing.T, generationID, service, errorClass string, observedAt time.Time) facts.Envelope {
	t.Helper()
	svc, class := service, errorClass
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: awsCarryRegion, ServiceKind: &svc,
		WarningKind: "loader_failed", ErrorClass: &class,
		Attributes: map[string]any{"operation": "Load", "resource": "region:" + awsCarryRegion, "effect": "loader-failed"},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn:" + service + ":" + awsCarryRegion,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn:" + service, RecordID: service + ":" + awsCarryRegion},
		Payload:   payload,
	})
}

// awsCarryResourceTypes names the resource type each fixture service emits.
var awsCarryResourceTypes = map[string]string{
	"guardduty":  "aws_guardduty_detector",
	"inspector2": "aws_inspector2_account",
	"s3":         "aws_s3_bucket",
}

func awsCarryResource(generationID, service, key string, observedAt time.Time) facts.Envelope {
	payload := map[string]any{
		"account_id": "123456789012", "region": awsCarryRegion, "service_kind": service,
		"arn": "arn:aws:" + service + ":" + awsCarryRegion + ":123456789012:" + key, "resource_id": key,
		"size_bytes": 12345678901234567,
	}
	// A service with no entry leaves resource_type absent, so commit's decode
	// check rejects the fixture instead of accepting an empty type.
	if resourceType, ok := awsCarryResourceTypes[service]; ok {
		payload["resource_type"] = resourceType
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://" + service, RecordID: key},
		Payload:   payload,
	})
}

func awsCarryFinding(generationID, service, findingID, state string, observedAt time.Time) facts.Envelope {
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "cloud_security_finding", SchemaVersion: "1.0.0", StableKey: service + ":" + findingID,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: findingID, RecordID: findingID},
		Payload: map[string]any{
			"provider": "aws", "source_service": service, "account_id": "123456789012", "region": awsCarryRegion,
			"finding_id": findingID, "dedup_key": service + ":" + findingID,
			"finding_type":   "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
			"severity_label": "HIGH", "record_state": state, "affected_resources": []map[string]any{},
		},
	})
}

type carryPlanFactScan struct {
	node    string
	indexes []string
}

func parseCarryPlanNode(line string, lineIndex int) (int, string, bool) {
	if lineIndex == 0 {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			header, _, _ := strings.Cut(trimmed, "  (")
			return 0, strings.TrimSpace(header), true
		}
		return 0, "", false
	}
	arrow := strings.Index(line, "->  ")
	if arrow < 0 || strings.TrimSpace(line[:arrow]) != "" {
		return 0, "", false
	}
	header, _, _ := strings.Cut(line[arrow+len("->  "):], "  (")
	return arrow, strings.TrimSpace(header), true
}

func planIdentBase(ident string) string {
	ident = strings.Trim(ident, `"`)
	if dot := strings.LastIndex(ident, "."); dot >= 0 {
		ident = strings.Trim(ident[dot+1:], `"`)
	}
	return ident
}

// extractCarryPlanFactScans finds every scan node targeting fact_records in an
// EXPLAIN (ANALYZE, BUFFERS) text plan and records its backing index names.
func extractCarryPlanFactScans(plan string) []carryPlanFactScan {
	lines := strings.Split(plan, "\n")
	var scans []carryPlanFactScan
	for i, line := range lines {
		indent, header, ok := parseCarryPlanNode(line, i)
		if !ok {
			continue
		}
		beforeOn, afterOn, hasOn := strings.Cut(header, " on ")
		fields := strings.Fields(afterOn)
		if !hasOn || len(fields) == 0 {
			continue
		}
		rel := planIdentBase(fields[0])
		if rel != "fact_records" && rel != "fact_records_cloud_infra" {
			continue
		}
		scan := carryPlanFactScan{node: header}
		if scanType, idxPart, ok := strings.Cut(beforeOn, " using "); ok && strings.Contains(scanType, "Index") {
			if idxFields := strings.Fields(idxPart); len(idxFields) > 0 {
				scan.indexes = []string{planIdentBase(idxFields[0])}
			}
		} else if strings.HasSuffix(beforeOn, "Bitmap Heap Scan") {
			for j := i + 1; j < len(lines); j++ {
				childIndent, childHeader, childOK := parseCarryPlanNode(lines[j], j)
				if !childOK {
					continue
				}
				if childIndent <= indent {
					break
				}
				if idxRest, ok := strings.CutPrefix(childHeader, "Bitmap Index Scan on "); ok {
					if idxFields := strings.Fields(idxRest); len(idxFields) > 0 {
						scan.indexes = append(scan.indexes, planIdentBase(idxFields[0]))
					}
				}
			}
		}
		scans = append(scans, scan)
	}
	return scans
}

// assertCarryPlanBounded fails a reader plan that scans fact_records without a
// (scope_id, generation_id) index, seq-scans fact_records or scope_generations,
// or spills to disk.
func assertCarryPlanBounded(t *testing.T, plan string, wantNestLoop bool) {
	t.Helper()
	assertCarryPlanBoundedScans(t, plan, wantNestLoop, 1)
}

// assertCarryPlanBoundedScans verifies every fact_records scan node uses a
// (scope_id, generation_id) index, with at least minFactScans scans (and at
// least one fact_records_scope_generation_idx scan for the two-arm query).
func assertCarryPlanBoundedScans(t *testing.T, plan string, wantNestLoop bool, minFactScans int) {
	t.Helper()
	if wantNestLoop {
		for _, join := range []string{"Hash Join", "Merge Join"} {
			if strings.Contains(plan, join) {
				t.Fatalf("hash join disabled but the plan still has a %s, not the nested-loop shape", join)
			}
		}
		if !strings.Contains(plan, "Nested Loop") {
			t.Fatal("hash join disabled but the plan has no Nested Loop")
		}
	}
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "Seq Scan on scope_generations") {
			t.Fatalf("carry reader plan seq-scans scope_generations")
		}
		if strings.Contains(line, "Seq Scan on fact_records ") || strings.Contains(line, "Seq Scan on fact_records_cloud_infra") {
			t.Fatalf("carry reader plan seq-scans fact_records")
		}
		if strings.Contains(line, "Seq Scan on fact_records_") && !strings.Contains(line, "rows=0 ") && !strings.Contains(line, "rows=0.00 ") {
			t.Fatalf("carry reader plan seq-scans non-empty sibling partition: %s", strings.TrimSpace(line))
		}
	}
	scans := extractCarryPlanFactScans(plan)
	if len(scans) < minFactScans {
		t.Fatalf("carry reader plan has %d fact_records scan node(s), want at least %d:\n%s", len(scans), minFactScans, plan)
	}
	scopeGenIdxScans := 0
	for _, scan := range scans {
		if len(scan.indexes) == 0 {
			t.Fatalf("carry reader plan scans fact_records without a bounded index: %q", scan.node)
		}
		for _, idx := range scan.indexes {
			switch {
			case idx == "fact_records_scope_generation_idx" ||
				(strings.HasPrefix(idx, "fact_records_") && strings.Contains(idx, "_scope_id_generation_id_fact_")):
				scopeGenIdxScans++
			case idx == "fact_records_scope_generation_keyset_idx" ||
				(strings.HasPrefix(idx, "fact_records_") && strings.Contains(idx, "_scope_id_generation_id_obs")):
			default:
				t.Fatalf("carry reader plan scans fact_records via unexpected index %q in %q", idx, scan.node)
			}
		}
	}
	if minFactScans >= 2 && scopeGenIdxScans == 0 {
		t.Fatalf("mixed two-arm carry reader plan did not use fact_records_scope_generation_idx:\n%s", plan)
	}
	for _, spill := range []string{"temp read", "Storage: Disk", "external merge", "external sort"} {
		if strings.Contains(plan, spill) {
			t.Fatalf("carry reader plan spills to disk (%s)", spill)
		}
	}
}
