// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

type purgeCall struct {
	scopeID        string
	generationID   string
	retirementHint string
}

type recordingWriter struct {
	sbom        []pgsupply.SBOMComponentWrite
	alerts      []pgsupply.ScanningAlertWrite
	purges      []purgeCall
	purgeResult pgsupply.WriteResult
	purgeErr    error
	cicd        []pgsupply.CICDWrite
}

func (w *recordingWriter) ReplaceSBOMComponents(_ context.Context, write pgsupply.SBOMComponentWrite) (pgsupply.WriteResult, error) {
	w.sbom = append(w.sbom, write)
	return pgsupply.WriteResult{Tables: map[string]pgsupply.TableResult{pgsupply.TableSBOMComponents: {Upserted: int64(len(write.Components))}}}, nil
}

func (w *recordingWriter) UpsertScanningAlerts(_ context.Context, write pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error) {
	w.alerts = append(w.alerts, write)
	return pgsupply.WriteResult{}, nil
}

func (w *recordingWriter) PurgeRetiredScopeScanningAlerts(_ context.Context, scopeID, generationID, retirementHint string) (pgsupply.WriteResult, error) {
	w.purges = append(w.purges, purgeCall{scopeID: scopeID, generationID: generationID, retirementHint: retirementHint})
	return w.purgeResult, w.purgeErr
}

func (w *recordingWriter) UpsertCICD(_ context.Context, write pgsupply.CICDWrite) (pgsupply.WriteResult, error) {
	w.cicd = append(w.cicd, write)
	return pgsupply.WriteResult{}, nil
}

var observed = time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)

func envelope(id, kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, ScopeID: "scope-1", GenerationID: "gen-1", FactKind: kind, StableFactKey: "stable-" + id,
		FencingToken: 4, ObservedAt: observed, Payload: payload,
	}
}

func TestProjectSBOMComponentsJoinsContextAndReplacesOnlyCleanDocuments(t *testing.T) {
	writer := &recordingWriter{}
	foreign := envelope("foreign", chain.SBOMComponentFactKind, map[string]any{"document_id": "doc-a", "component_id": "x"})
	foreign.ScopeID = "other-scope"
	result, err := NewProjector(writer, nil).ProjectSBOMComponents(context.Background(), SBOMRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{
			envelope("d-a", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"}),
			envelope("d-b", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-b"}),
			envelope("c-1", chain.SBOMComponentFactKind, map[string]any{
				"document_id": "doc-a", "component_id": "pkg-1", "purl": "pkg:npm/left-pad@1.3.0", "name": "left-pad",
				"version": "1.3.0", "licenses": []any{map[string]any{"id": "MIT"}, map[string]any{"name": "MIT"}, map[string]any{"expression": "MIT OR ISC"}},
			}),
			envelope("c-2", chain.SBOMComponentFactKind, map[string]any{"document_id": "doc-b", "bom_ref": "ref-2"}),
			envelope("c-bad", chain.SBOMComponentFactKind, map[string]any{"document_id": "doc-b", "purl": 42}),
			foreign,
		},
		Documents: map[string]DocumentContext{"doc-a": {SubjectDigest: "sha256:abc", RepositoryIDs: []string{"repository:r_2", "repository:r_1", "repository:r_1"}, WorkloadIDs: []string{"workload:w_1"}}},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(writer.sbom) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.sbom))
	}
	write := writer.sbom[0]
	if len(write.Components) != 2 {
		t.Fatalf("components = %+v, want c-1 and c-2 only (foreign scope and malformed excluded)", write.Components)
	}
	c1 := write.Components[0]
	if c1.ComponentKey != "pkg-1" || c1.SubjectDigest != "sha256:abc" || c1.PackageName != "left-pad" ||
		!slices.Equal(c1.Licenses, []string{"MIT", "MIT OR ISC"}) || !slices.Equal(c1.RepositoryIDs, []string{"repository:r_1", "repository:r_2"}) {
		t.Fatalf("c-1 row = %+v", c1)
	}
	if write.Components[1].ComponentKey != "ref-2" {
		t.Fatalf("c-2 key = %q, want the bom_ref", write.Components[1].ComponentKey)
	}
	if len(write.Documents) != 1 || write.Documents[0].DocumentID != "doc-a" {
		t.Fatalf("replaced documents = %+v, want doc-a only (doc-b has a quarantined component)", write.Documents)
	}
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "c-bad" {
		t.Fatalf("quarantined = %+v, want c-bad", result.Quarantined)
	}
}

func TestProjectSBOMComponentsQuarantinedComponentWithoutDocumentBlocksEveryPrune(t *testing.T) {
	writer := &recordingWriter{}
	result, err := NewProjector(writer, nil).ProjectSBOMComponents(context.Background(), SBOMRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{
			envelope("d-a", chain.SBOMDocumentFactKind, map[string]any{"document_id": "doc-a"}),
			envelope("c-1", chain.SBOMComponentFactKind, map[string]any{"document_id": "doc-a", "component_id": "p"}),
			envelope("c-orphan", chain.SBOMComponentFactKind, map[string]any{"component_id": "q"}),
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(writer.sbom[0].Documents) != 0 {
		t.Fatalf("replaced documents = %+v, want none", writer.sbom[0].Documents)
	}
	if len(result.Quarantined) != 1 || result.Quarantined[0].Field != "document_id" {
		t.Fatalf("quarantined = %+v, want c-orphan on document_id", result.Quarantined)
	}
}

func TestProjectScanningAlertsCopiesMetadataOnly(t *testing.T) {
	writer := &recordingWriter{}
	const rawSecret = "example-raw-secret-value-0001"
	secret := envelope("s-1", "security_alert.secret_scanning_alert", map[string]any{
		"repository_id": "repository:r_1", "secret_type": "example_token", "provider": "github",
		"provider_alert_number": 7, "provider_state": "open", "validity": "active",
		"push_protection_bypassed": true, "created_at": "2026-12-01T00:00:00Z",
	})
	// A collector that forwards the raw secret fails the closed-world decode:
	// the whole fact is quarantined, never partially stored.
	leaked := envelope("s-leak", "security_alert.secret_scanning_alert", map[string]any{
		"repository_id": "repository:r_1", "secret_type": "example_token", "provider_alert_number": 8, "secret": rawSecret,
	})
	tombstone := envelope("c-gone", "security_alert.code_scanning_alert", map[string]any{
		"repository_id": "repository:r_1", "rule_id": "js/xss", "provider_alert_id": "99",
	})
	tombstone.IsTombstone = true
	result, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{
			envelope("c-1", "security_alert.code_scanning_alert", map[string]any{
				"repository_id": "repository:r_1", "rule_id": "js/sql-injection", "provider_alert_id": "101",
				"severity": "high", "provider_state": "dismissed", "dismissed_at": "2026-12-02T00:00:00Z",
			}),
			secret,
			leaked,
			tombstone,
			envelope("s-bad", "security_alert.secret_scanning_alert", map[string]any{"repository_id": "repository:r_1", "secret_type": " "}),
			envelope("c-time", "security_alert.code_scanning_alert", map[string]any{"repository_id": "r", "rule_id": "x", "created_at": "yesterday"}),
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	write := writer.alerts[0]
	if len(write.Alerts) != 2 || len(write.Deletions) != 1 {
		t.Fatalf("alerts = %d deletions = %d, want 2 and 1; quarantined %+v", len(write.Alerts), len(write.Deletions), result.Quarantined)
	}
	if result.Built != len(write.Alerts)+len(write.Deletions) {
		t.Fatalf("result.Built = %d, want %d (alerts %d + deletions %d)", result.Built, len(write.Alerts)+len(write.Deletions), len(write.Alerts), len(write.Deletions))
	}
	code, secretRow := write.Alerts[0], write.Alerts[1]
	if code.AlertKind != pgsupply.AlertKindCodeScanning || code.AlertKey != "101" || code.State != "dismissed" || code.ClosedAt == nil {
		t.Fatalf("code row = %+v", code)
	}
	if secretRow.AlertKey != "7" || secretRow.SecretType != "example_token" || secretRow.Provider != "github" ||
		secretRow.PushProtectionBypassed == nil || !*secretRow.PushProtectionBypassed {
		t.Fatalf("secret row = %+v", secretRow)
	}
	if strings.Contains(fmt.Sprintf("%+v", write), rawSecret) {
		t.Fatal("a raw secret value reached the scanning alert write")
	}
	fields := map[string]bool{}
	for _, q := range result.Quarantined {
		fields[q.FactID+"/"+q.Field] = true
	}
	// rc.30 populates DecodeError.Field for blank-required and undeclared-key
	// rejections; the projector names created_at itself.
	if !fields["s-bad/secret_type"] || !fields["s-leak/secret"] || !fields["c-time/created_at"] || len(result.Quarantined) != 3 {
		t.Fatalf("quarantined = %+v, want s-bad/secret_type, s-leak/secret, and c-time/created_at", result.Quarantined)
	}
}

func TestProjectCICDJoinsEnvironmentAndProjectsDeploymentOnlyGenerations(t *testing.T) {
	writer := &recordingWriter{}
	_, err := NewProjector(writer, nil).ProjectCICD(context.Background(), CICDRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{
			envelope("r-1", facts.CICDRunFactKind, map[string]any{"provider": "github_actions", "run_id": "900", "workflow_name": "build", "status": "completed", "started_at": "2026-12-01T10:00:00Z"}),
			envelope("e-2", facts.CICDEnvironmentObservationFactKind, map[string]any{"provider": "github_actions", "run_id": "900", "environment": "staging"}),
			envelope("e-1", facts.CICDEnvironmentObservationFactKind, map[string]any{"provider": "github_actions", "run_id": "900", "run_attempt": "1", "environment": "prod"}),
			envelope("dep-1", facts.CICDDeploymentEventFactKind, map[string]any{"provider": "github", "deployment_id": "d-1", "environment": "prod", "sha": "abc", "state": "success", "ref": "main", "production_environment": true}),
		},
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	write := writer.cicd[0]
	if len(write.Runs) != 1 || write.Runs[0].RunAttempt != "1" || write.Runs[0].Environment != "prod" || write.Runs[0].StartedAt == nil {
		t.Fatalf("runs = %+v, want attempt 1 in prod", write.Runs)
	}
	dep := write.Deployments
	if len(dep) != 1 || dep[0].Status != "success" || dep[0].Branch != "main" || dep[0].CommitSHA != "abc" || dep[0].ProductionEnvironment == nil {
		t.Fatalf("deployments = %+v", dep)
	}

	writer = &recordingWriter{}
	if _, err := NewProjector(writer, nil).ProjectCICD(context.Background(), CICDRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{envelope("dep-2", facts.CICDDeploymentEventFactKind, map[string]any{"provider": "github", "deployment_id": "d-2", "environment": "qa", "sha": "def"})},
	}); err != nil {
		t.Fatalf("deployment-only project: %v", err)
	}
	if len(writer.cicd) != 1 || len(writer.cicd[0].Deployments) != 1 || len(writer.cicd[0].Runs) != 0 {
		t.Fatalf("deployment-only write = %+v, want one deployment and no runs", writer.cicd)
	}
}

// TestProjectCICDCopiesRunWorkflowIdentity pins the downstream half of #12974:
// the workflow_id and workflow_path the GitHub Actions collector now stamps on
// ci.run land on the cicd_runs_current row unchanged.
func TestProjectCICDCopiesRunWorkflowIdentity(t *testing.T) {
	writer := &recordingWriter{}
	if _, err := NewProjector(writer, nil).ProjectCICD(context.Background(), CICDRequest{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Envelopes: []facts.Envelope{envelope("r-1", facts.CICDRunFactKind, map[string]any{
			"provider": "github_actions", "run_id": "901", "workflow_name": "Deploy prod",
			"workflow_id": "161335", "workflow_path": ".github/workflows/deploy-prod.yml",
		})},
	}); err != nil {
		t.Fatalf("project: %v", err)
	}
	runs := writer.cicd[0].Runs
	if len(runs) != 1 || runs[0].WorkflowID != "161335" || runs[0].WorkflowPath != ".github/workflows/deploy-prod.yml" {
		t.Fatalf("runs = %+v, want workflow_id 161335 and workflow_path .github/workflows/deploy-prod.yml", runs)
	}
}

func TestProjectorSkipsTheWriteWhenNothingIsOwned(t *testing.T) {
	writer := &recordingWriter{}
	other := envelope("r-1", facts.CICDRunFactKind, map[string]any{"provider": "github_actions", "run_id": "1"})
	other.GenerationID = "gen-0"
	if _, err := NewProjector(writer, nil).ProjectCICD(context.Background(), CICDRequest{ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: []facts.Envelope{other}}); err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(writer.cicd) != 0 {
		t.Fatalf("writes = %d, want 0 for another generation's facts", len(writer.cicd))
	}
	if _, err := (&Projector{}).ProjectCICD(context.Background(), CICDRequest{}); err == nil {
		t.Fatal("projector without a writer returned nil error")
	}
}
