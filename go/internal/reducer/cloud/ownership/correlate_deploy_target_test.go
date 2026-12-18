// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

const zipLambdaName = "acme-user-migration-lambda"

func deployRecord(repoID, name string) pgownership.WorkflowDeployTargetRecord {
	return pgownership.WorkflowDeployTargetRecord{
		FactID:       "wf-deploy:" + repoID,
		RepositoryID: repoID,
		FunctionName: name,
		WorkflowPath: ".github/workflows/deploy-prod.yml",
		JobName:      "deploy",
		LineNumber:   17,
	}
}

func deploySnapshot(records ...pgownership.WorkflowDeployTargetRecord) GraphEvidenceSnapshot {
	return GraphEvidenceSnapshot{LambdaDeployTargets: IndexLambdaDeployTargets(records)}
}

func TestWorkflowLambdaDeployTargetAdmitsDerivedZipLambdaOwner(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	decisions := Correlate([]TargetResource{target}, nil, deploySnapshot(deployRecord("repo:acme-user-migration-lambda", zipLambdaName)))
	if len(decisions) != 1 {
		t.Fatalf("len(decisions) = %d, want 1", len(decisions))
	}
	d := decisions[0]
	if d.Outcome != OutcomeAdmitted || d.MatchBasis != MatchBasisWorkflowLambdaDeployTarget ||
		d.RepositoryID != "repo:acme-user-migration-lambda" || d.MatchKey != zipLambdaName ||
		d.Confidence != 0.80 {
		t.Fatalf("decision = %+v, want admitted workflow_lambda_deploy_target", d)
	}
	if !slices.Equal(d.EvidenceRefs, []string{".github/workflows/deploy-prod.yml:17"}) {
		t.Fatalf("EvidenceRefs = %v, want workflow file:line", d.EvidenceRefs)
	}
	rows := d.EdgeRows()
	if len(rows) != 1 {
		t.Fatalf("EdgeRows = %d, want 1", len(rows))
	}
	if rows[0]["source_confidence"] != SourceConfidenceDerived ||
		rows[0]["match_basis"] != "workflow_lambda_deploy_target" {
		t.Fatalf("edge row = %#v, want derived workflow_lambda_deploy_target", rows[0])
	}
	if refs, _ := rows[0]["evidence_refs"].([]string); !slices.Equal(refs, d.EvidenceRefs) {
		t.Fatalf("edge evidence_refs = %#v, want %v", rows[0]["evidence_refs"], d.EvidenceRefs)
	}
}

func TestWorkflowLambdaDeployTargetAmbiguousWhenTwoReposDeploySameName(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	decisions := Correlate([]TargetResource{target}, nil, deploySnapshot(
		deployRecord("repo:acme-user-migration-lambda", zipLambdaName),
		deployRecord("repo:fork-of-user-migration", zipLambdaName),
	))
	d := decisions[0]
	if d.Outcome != OutcomeAmbiguous || d.Reason != "tier2b_multiple_workflow_lambda_deploy_repos" {
		t.Fatalf("decision = %+v, want ambiguous with no fallthrough", d)
	}
	if rows := d.EdgeRows(); len(rows) != 0 {
		t.Fatalf("ambiguous decision emitted edges: %#v", rows)
	}
}

func TestWorkflowLambdaDeployTargetAmbiguityDoesNotFallThroughToIaC(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	evidence := deploySnapshot(
		deployRecord("repo:a", zipLambdaName),
		deployRecord("repo:b", zipLambdaName),
	)
	evidence.IaCByResourceUID = map[string][]IaCDeclaration{
		target.UID: {{ResourceUID: target.UID, RepositoryID: "repo:terraform-stack", MatchKey: target.ARN}},
	}
	d := Correlate([]TargetResource{target}, nil, evidence)[0]
	if d.Outcome != OutcomeAmbiguous || d.RepositoryID != "" {
		t.Fatalf("decision = %+v, want ambiguous with no IaC fallthrough", d)
	}
}

func TestWorkflowLambdaDeployTargetRejectsMismatchedAccountRegionAndName(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	wrongAccount := deployRecord("repo:a", zipLambdaName)
	wrongAccount.AccountID = "999999999999"
	wrongRegion := deployRecord("repo:b", zipLambdaName)
	wrongRegion.Region = "eu-west-1"
	otherName := deployRecord("repo:c", "some-other-function")
	d := Correlate([]TargetResource{target}, nil, deploySnapshot(wrongAccount, wrongRegion, otherName))[0]
	if d.Outcome != OutcomeUnresolved || d.RepositoryID != "" {
		t.Fatalf("decision = %+v, want unresolved (no false edge for wrong account/region/name)", d)
	}
}

func TestWorkflowLambdaDeployTargetMatchingAccountAndRegionAdmits(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	rec := deployRecord("repo:a", zipLambdaName)
	rec.AccountID = testAccount
	rec.Region = testRegion
	wrong := deployRecord("repo:b", zipLambdaName)
	wrong.AccountID = "999999999999"
	d := Correlate([]TargetResource{target}, nil, deploySnapshot(rec, wrong))[0]
	if d.Outcome != OutcomeAdmitted || d.RepositoryID != "repo:a" {
		t.Fatalf("decision = %+v, want admitted repo:a (account-scoped row disambiguates)", d)
	}
}

func TestWorkflowLambdaDeployTargetTruncatedFailsClosed(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	evidence := GraphEvidenceSnapshot{}
	evidence.Truncated.LambdaDeployTargets = true
	d := Correlate([]TargetResource{target}, nil, evidence)[0]
	if d.Outcome != OutcomeRejectedNegative || d.Reason != string(RejectionReasonLookupTruncated) {
		t.Fatalf("decision = %+v, want lookup_truncated rejection", d)
	}
}

func TestWorkflowLambdaDeployTargetPrecedesIaCAndYieldsToExactImage(t *testing.T) {
	t.Parallel()

	zip := makeLambdaTarget(zipLambdaName, "")
	evidence := deploySnapshot(deployRecord("repo:code", zipLambdaName))
	evidence.IaCByResourceUID = map[string][]IaCDeclaration{
		zip.UID: {{ResourceUID: zip.UID, RepositoryID: "repo:terraform-stack", MatchKey: zip.ARN}},
	}
	if d := Correlate([]TargetResource{zip}, nil, evidence)[0]; d.MatchBasis != MatchBasisWorkflowLambdaDeployTarget || d.RepositoryID != "repo:code" {
		t.Fatalf("zip decision = %+v, want deploy target to precede IaC", d)
	}

	image := makeLambdaTarget("image-fn", testECRHost+"/team/image-fn:v1")
	imageEvidence := deploySnapshot(deployRecord("repo:deployer", "image-fn"))
	imageEvidence.LambdaBuiltFrom = map[string][]LambdaImageBuiltFrom{
		image.UID: {{LambdaUID: image.UID, RepositoryID: "repo:image-src", ImageDigest: "sha256:abc"}},
	}
	if d := Correlate([]TargetResource{image}, nil, imageEvidence)[0]; d.MatchBasis != MatchBasisLambdaImageExactBuiltFrom || d.RepositoryID != "repo:image-src" {
		t.Fatalf("image decision = %+v, want exact image tier to win", d)
	}
}

func TestLambdaDeployTargetLookupNamesUsesARNFunctionSegment(t *testing.T) {
	t.Parallel()

	withQualifier := makeLambdaTarget("fn-a", "")
	withQualifier.ARN += ":live"
	withQualifier.Name = "display-name"
	names := LambdaDeployTargetLookupNames([]TargetResource{withQualifier, makeLambdaTarget("fn-b", ""), makeECRTarget("team/api")})
	if !slices.Equal(names, []string{"fn-a", "fn-b"}) {
		t.Fatalf("names = %v, want [fn-a fn-b]", names)
	}
}

type fakeDeployTargetLookup struct {
	records   []pgownership.WorkflowDeployTargetRecord
	truncated bool
	err       error
	lastNames []string
}

func (f *fakeDeployTargetLookup) ListActiveWorkflowLambdaDeployTargets(
	_ context.Context,
	names []string,
) ([]pgownership.WorkflowDeployTargetRecord, bool, error) {
	f.lastNames = append([]string(nil), names...)
	return f.records, f.truncated, f.err
}

func TestHandlerWritesDerivedEdgeForZipLambdaDeployTarget(t *testing.T) {
	t.Parallel()

	writer := &fakeEdgeWriter{}
	lookup := &fakeDeployTargetLookup{records: []pgownership.WorkflowDeployTargetRecord{
		deployRecord("repo:acme-user-migration-lambda", zipLambdaName),
	}}
	handler := Handler{
		FactLoader: fakeFactLoader{envelopes: []facts.Envelope{
			lambdaFactEnvelope("fact-lambda-1", ResourceTypeLambdaFunction, zipLambdaName, "", ""),
		}},
		EdgeWriter:         writer,
		EvidenceReader:     fakeEvidenceReader{},
		DeployTargetLookup: lookup,
	}
	res, err := handler.Handle(context.Background(), validTestIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !slices.Equal(lookup.lastNames, []string{zipLambdaName}) {
		t.Fatalf("lookup names = %v, want [%s]", lookup.lastNames, zipLambdaName)
	}
	if len(writer.writtenRows) != 1 || res.CanonicalWrites != 1 {
		t.Fatalf("rows=%d writes=%d, want one derived edge", len(writer.writtenRows), res.CanonicalWrites)
	}
	if writer.writtenRows[0]["match_basis"] != "workflow_lambda_deploy_target" {
		t.Fatalf("row = %#v", writer.writtenRows[0])
	}
}

func TestHandlerDeployTargetLookupTruncatedWritesNoEdges(t *testing.T) {
	t.Parallel()

	writer := &fakeEdgeWriter{}
	handler := Handler{
		FactLoader: fakeFactLoader{envelopes: []facts.Envelope{
			lambdaFactEnvelope("fact-lambda-1", ResourceTypeLambdaFunction, zipLambdaName, "", ""),
		}},
		EdgeWriter:     writer,
		EvidenceReader: fakeEvidenceReader{},
		DeployTargetLookup: &fakeDeployTargetLookup{
			truncated: true,
			records:   []pgownership.WorkflowDeployTargetRecord{deployRecord("repo:a", zipLambdaName)},
		},
	}
	res, err := handler.Handle(context.Background(), validTestIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writtenRows) != 0 || !strings.Contains(res.EvidenceSummary, "1 rejected_negative") {
		t.Fatalf("rows=%d summary=%q, want fail-closed truncation", len(writer.writtenRows), res.EvidenceSummary)
	}
}

func TestIndexLambdaDeployTargetsSkipsBlankNameAndBlankRepository(t *testing.T) {
	t.Parallel()

	blankName := deployRecord("repo:a", "  ")
	blankRepo := deployRecord("  ", zipLambdaName)
	good := deployRecord("repo:good", zipLambdaName)
	indexed := IndexLambdaDeployTargets([]pgownership.WorkflowDeployTargetRecord{blankName, blankRepo, good})
	if len(indexed) != 1 || len(indexed[zipLambdaName]) != 1 ||
		indexed[zipLambdaName][0].RepositoryID != "repo:good" {
		t.Fatalf("indexed = %#v, want only the fully named record under %s", indexed, zipLambdaName)
	}
	if _, ok := indexed[""]; ok {
		t.Fatalf("indexed has a blank-name bucket: %#v", indexed)
	}
}

func TestCorrelateLambdaWithEmptyARNAndNameStaysUnresolved(t *testing.T) {
	t.Parallel()

	target := TargetResource{
		UID:          "cr:lambda:unnamed",
		AccountID:    testAccount,
		Region:       testRegion,
		ResourceType: ResourceTypeLambdaFunction,
	}
	evidence := deploySnapshot(deployRecord("repo:a", zipLambdaName))
	d := Correlate([]TargetResource{target}, nil, evidence)[0]
	if d.Outcome != OutcomeUnresolved || d.RepositoryID != "" || d.MatchBasis != "" {
		t.Fatalf("decision = %+v, want unresolved with no owner for a nameless Lambda", d)
	}
	if rows := d.EdgeRows(); len(rows) != 0 {
		t.Fatalf("nameless Lambda emitted edges: %#v", rows)
	}
}

func TestDeployTargetMatchesLambdaRequiresRepositoryID(t *testing.T) {
	t.Parallel()

	target := makeLambdaTarget(zipLambdaName, "")
	blank := deployRecord("   ", zipLambdaName)
	if deployTargetMatchesLambda(blank, target) {
		t.Fatalf("blank RepositoryID record matched, want no match")
	}
	named := deployRecord("repo:a", zipLambdaName)
	if !deployTargetMatchesLambda(named, target) {
		t.Fatalf("named record did not match, want match")
	}
}

func TestCorrelateTargetsDeployLookupErrorIsNotTruncated(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	handler := Handler{DeployTargetLookup: &fakeDeployTargetLookup{err: boom}}
	decisions, edgeRows, workflowTruncated, err := handler.correlateTargets(
		context.Background(), validTestIntent(), []TargetResource{makeLambdaTarget(zipLambdaName, "")},
	)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if workflowTruncated {
		t.Fatalf("workflowTruncated = true on lookup error, want false")
	}
	if decisions != nil || edgeRows != nil {
		t.Fatalf("decisions=%v edgeRows=%v, want nil on error", decisions, edgeRows)
	}
}

func TestHandlerDeployTargetLookupErrorIsWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	handler := Handler{
		FactLoader: fakeFactLoader{envelopes: []facts.Envelope{
			lambdaFactEnvelope("fact-lambda-1", ResourceTypeLambdaFunction, zipLambdaName, "", ""),
		}},
		EdgeWriter:         &fakeEdgeWriter{},
		DeployTargetLookup: &fakeDeployTargetLookup{err: boom},
	}
	if _, err := handler.Handle(context.Background(), validTestIntent()); !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped boom", err)
	}
}
