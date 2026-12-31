// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
)

// postureRecordingWriter adds the posture graph calls to the retract recorder.
type postureRecordingWriter struct {
	retractRecordingWriter
	activePostureUIDs []string
}

func (w *postureRecordingWriter) WriteVulnerabilityPostures(context.Context, []secfinding.PostureRow, string, string) error {
	return nil
}

func (w *postureRecordingWriter) RetractVulnerabilityPostures(_ context.Context, _ []string, _ string, activeUIDs []string) error {
	w.activePostureUIDs = slices.Clone(activeUIDs)
	return nil
}

// storedPosture is one cloud_vulnerability_posture_current row the proof reads.
type storedPosture struct {
	ResourceID, GenerationID, ScanStatus string
	Truncated                            bool
	ObservedAt                           time.Time
}

func awsCarryPosture(generationID, resourceID string, truncated bool, observedAt time.Time) facts.Envelope {
	status := "ACTIVE"
	if truncated {
		status = "TRUNCATED"
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0", StableKey: "posture:" + resourceID,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: resourceID, RecordID: resourceID},
		Payload: map[string]any{
			"provider": "aws", "source_service": "inspector2", "account_id": "123456789012", "region": awsCarryRegion,
			"resource_type": "aws_ec2_instance", "resource_id": resourceID,
			"scan_status": status, "truncated": truncated,
			"critical_count": 1, "high_count": 0, "medium_count": 0, "low_count": 0, "informational_count": 0,
			"total_findings_count": 1, "public_exploit_count": 0, "critical_with_exploit_and_fix_count": 0,
			"fix_os_update": 0, "fix_kernel_reboot": 0, "fix_app_dep": 0, "no_fix_yet": 1,
		},
	})
}

// awsCarryPostureCut is the warning of a posture read cut at the claim
// deadline.
func awsCarryPostureCut(t *testing.T, generationID string, observedAt time.Time) facts.Envelope {
	t.Helper()
	service, class := "inspector2", awsv1.ErrorClassNetworkTimeout
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: awsCarryRegion, ServiceKind: &service,
		WarningKind: awsv1.WarningKindLoaderFailed, ErrorClass: &class,
		Attributes: map[string]any{
			"effect": cloud.AWSWarningEffectPostureTruncated, "stream": "coverage", "stop_reason": "claim_deadline",
		},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn:posture:" + awsCarryRegion,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn:posture", RecordID: "inspector2:" + awsCarryRegion},
		Payload:   payload,
	})
}

// reducePostures runs the production finding handler over the active
// generation with the real posture store. It returns the resource ids the graph
// retraction keeps and the stored rows, both sorted by resource id.
func (p *awsCarryProof) reducePostures(generationID string, resourceIDs []string) ([]string, []storedPosture) {
	p.t.Helper()
	writer := &postureRecordingWriter{}
	handler := finding.Handler{
		FactLoader: factstore.NewFactStore(SQLDB{DB: p.database}), GraphWriter: writer,
		PostureStore: cloudposture.NewPostureStore(SQLDB{DB: p.database}),
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-" + generationID, Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: awsCarryScopeID, GenerationID: generationID,
	}); err != nil {
		p.t.Fatalf("reduce postures for %s: %v", generationID, err)
	}
	var kept []string
	for _, id := range resourceIDs {
		uid := finding.ComputePostureUID(awsCarryScopeID, "aws", "inspector2", "123456789012", awsCarryRegion, "aws_ec2_instance", id)
		if slices.Contains(writer.activePostureUIDs, uid) {
			kept = append(kept, id)
		}
	}
	if len(kept) != len(writer.activePostureUIDs) {
		p.t.Fatalf("graph keeps %d posture UIDs, only %v of them known", len(writer.activePostureUIDs), kept)
	}
	sort.Strings(kept)
	result, err := p.database.QueryContext(context.Background(), `
SELECT resource_id, generation_id, scan_status, truncated, observed_at
FROM cloud_vulnerability_posture_current WHERE scope_id = $1 ORDER BY resource_id`, awsCarryScopeID)
	if err != nil {
		p.t.Fatalf("read postures for %s: %v", generationID, err)
	}
	defer func() { _ = result.Close() }()
	var stored []storedPosture
	for result.Next() {
		var row storedPosture
		if err := result.Scan(&row.ResourceID, &row.GenerationID, &row.ScanStatus, &row.Truncated, &row.ObservedAt); err != nil {
			p.t.Fatalf("scan posture: %v", err)
		}
		row.ObservedAt = row.ObservedAt.UTC()
		stored = append(stored, row)
	}
	if err := result.Err(); err != nil {
		p.t.Fatalf("iterate postures: %v", err)
	}
	return kept, stored
}

// postureCutMarker is the part of a generation's carry marker the proof checks.
type postureCutMarker struct {
	Effect       string `json:"effect"`
	CarriedFacts int    `json:"carried_facts"`
}

// TestAWSCarryForwardPostureCutLive proves the #12540 carry end to end on the
// production carrier, commit path, finding reducer, and posture store: a cut
// posture read keeps the prior rows it did not re-emit, in the store and in the
// graph's active set; rows past the bound drop; a complete read prunes.
func TestAWSCarryForwardPostureCutLive(t *testing.T) {
	p := openAWSCarryProof(t)
	start := p.now
	account := func(generationID string) facts.Envelope {
		return awsCarryResource(generationID, "inspector2", "inspector2-account", start)
	}
	all := []string{"i-a", "i-b", "i-c", "i-d"}
	// claimAt moves the host clock and the committed generation's observed_at,
	// which the posture store prunes against, as a real claim advances both.
	claimAt := func(at time.Time) {
		p.setNow(at)
		p.clock = at
	}
	step := func(generationID string, wantKept []string, wantStored []storedPosture) {
		t.Helper()
		kept, stored := p.reducePostures(generationID, all)
		if !reflect.DeepEqual(kept, wantKept) {
			t.Fatalf("%s: graph keeps %v, want %v", generationID, kept, wantKept)
		}
		if !reflect.DeepEqual(stored, wantStored) {
			t.Fatalf("%s: stored postures = %+v, want %+v", generationID, stored, wantStored)
		}
	}
	row := func(id, generationID string, truncated bool, observedAt time.Time) storedPosture {
		status := "ACTIVE"
		if truncated {
			status = "TRUNCATED"
		}
		return storedPosture{id, generationID, status, truncated, observedAt}
	}

	// A complete read of three resources.
	p.planAndCommit("gen-1", []facts.Envelope{
		account("gen-1"), awsCarryPosture("gen-1", "i-a", false, start),
		awsCarryPosture("gen-1", "i-b", false, start), awsCarryPosture("gen-1", "i-c", false, start),
	})
	step("gen-1", []string{"i-a", "i-b", "i-c"}, []storedPosture{
		row("i-a", "gen-1", false, start), row("i-b", "gen-1", false, start), row("i-c", "gen-1", false, start),
	})

	// A cut read re-emits i-a only: i-b and i-c carry, i-a takes the fresh row.
	cutAt := start.Add(time.Hour)
	claimAt(cutAt)
	result := p.planAndCommit("gen-2", []facts.Envelope{
		account("gen-2"), awsCarryPosture("gen-2", "i-a", true, cutAt), awsCarryPostureCut(t, "gen-2", cutAt),
	})
	if len(result.Facts) != 2 {
		t.Fatalf("gen-2 carried %d facts, want 2", len(result.Facts))
	}
	var markers []postureCutMarker
	if err := json.Unmarshal([]byte(p.marker("gen-2")), &markers); err != nil {
		t.Fatalf("decode gen-2 marker %q: %v", p.marker("gen-2"), err)
	}
	if want := []postureCutMarker{{cloud.AWSWarningEffectPostureTruncated, 2}}; !reflect.DeepEqual(markers, want) {
		t.Fatalf("gen-2 markers = %+v, want %+v", markers, want)
	}
	step("gen-2", []string{"i-a", "i-b", "i-c"}, []storedPosture{
		row("i-a", "gen-2", true, cutAt), row("i-b", "gen-2", false, start), row("i-c", "gen-2", false, start),
	})

	// A cut past the bound: i-b and i-c keep their first observed_at, expire,
	// and are pruned.
	lateAt := start.Add(73 * time.Hour)
	claimAt(lateAt)
	result = p.planAndCommit("gen-3", []facts.Envelope{
		account("gen-3"), awsCarryPosture("gen-3", "i-a", true, lateAt), awsCarryPostureCut(t, "gen-3", lateAt),
	})
	if len(result.Facts) != 0 || p.marker("gen-3") != "" {
		t.Fatalf("gen-3 carried %d facts with marker %q, want none past the bound", len(result.Facts), p.marker("gen-3"))
	}
	step("gen-3", []string{"i-a"}, []storedPosture{row("i-a", "gen-3", true, lateAt)})

	// A complete read still prunes.
	nextAt := lateAt.Add(time.Hour)
	claimAt(nextAt)
	p.planAndCommit("gen-4", []facts.Envelope{account("gen-4"), awsCarryPosture("gen-4", "i-d", false, nextAt)})
	step("gen-4", []string{"i-d"}, []storedPosture{row("i-d", "gen-4", false, nextAt)})
}

// sourceQueryCapture records the source read the carrier asks for.
type sourceQueryCapture struct{ queries []awscarry.SourceQuery }

func (c *sourceQueryCapture) ReadCarrySource(_ context.Context, query awscarry.SourceQuery) (awscarry.Source, error) {
	c.queries = append(c.queries, query)
	return awscarry.Source{}, nil
}

func (c *sourceQueryCapture) VerifySourceWriter(awscarry.Verification) collector.GenerationStateWriter {
	return nil
}

// TestAWSCarryForwardPostureReaderPlanLive explains the reader statement the
// carrier sends for a cut posture read, over a source holding 5,000 posture
// rows among the plan seed's other rows, and checks it returns them all.
func TestAWSCarryForwardPostureReaderPlanLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryBaseline(p)
	seedCarryPlanVolume(t, p)
	// Seeded after the volume, which multiplies every gen-1 row.
	for _, statement := range []string{
		`INSERT INTO fact_records
		 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
		   || jsonb_build_object('fact_id', f.fact_id || '-posture-' || n,
		        'fact_kind', 'cloud_resource_vulnerability_posture',
		        'domain_family', fact_domain_family('cloud_resource_vulnerability_posture'),
		        'stable_fact_key', 'posture-' || n,
		        'payload', jsonb_build_object('provider', 'aws', 'source_service', 'inspector2',
		          'account_id', '123456789012', 'region', 'us-east-1',
		          'resource_type', 'aws_ec2_instance', 'resource_id', 'i-' || n)))).*
		 FROM fact_records f, generate_series(1, 5000) n
		 WHERE f.scope_id = '` + awsCarryScopeID + `' AND f.generation_id = 'gen-1' AND f.stable_fact_key = 'bucket-1'`,
		`ANALYZE fact_records`,
	} {
		if _, err := p.database.ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("seed posture rows: %v\n%s", err, statement)
		}
	}

	capture := &sourceQueryCapture{}
	carrier, err := awscarry.NewCarrier(awscarry.CarrierConfig{
		Store: capture, ComponentID: awsCarryComponentID, MaxAge: awscarry.DefaultMaxAge,
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	if _, err := carrier.Carry(context.Background(), p.item("gen-2"),
		[]facts.Envelope{awsCarryPostureCut(t, "gen-2", p.now)}, nil); err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(capture.queries) != 1 {
		t.Fatalf("carrier source reads = %d, want 1 posture read", len(capture.queries))
	}
	query := capture.queries[0]

	reader, err := carry.NewStore(SQLDB{DB: p.database})
	if err != nil {
		t.Fatalf("carry.NewStore() error = %v", err)
	}
	source, err := reader.ReadCarrySource(context.Background(), query)
	if err != nil || source.GenerationID != "gen-1" || len(source.Facts) != 5000 {
		t.Fatalf("ReadCarrySource() = %d rows of %q (err %v), want the 5000 posture rows of gen-1",
			len(source.Facts), source.GenerationID, err)
	}
	for _, mode := range []struct {
		name        string
		disableHash bool
	}{{name: "planner choice"}, {name: "hash join disabled", disableHash: true}} {
		t.Run(mode.name, func(t *testing.T) {
			plan, _ := explainCarryQuery(t, p, query, mode.disableHash)
			t.Logf("posture carry reader plan:\n%s", plan)
			assertCarryPlanBounded(t, plan, mode.disableHash)
		})
	}
}
