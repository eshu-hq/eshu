// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type firstPartyConformanceSpec struct {
	name            string
	factKind        string
	keyAttr         string
	evidenceKey     string
	extraAttrs      map[string]any
	expectKind      string
	keyPrimary      string
	keySibling      string
	repoPrimary     string
	repoSibling     string
	deployPrimary   string
	deploySibling   string
	driftOrFindAttr string
	driftOrFindVal  string
}

func firstPartyConformanceSpecs() []firstPartyConformanceSpec {
	return []firstPartyConformanceSpec{
		{
			name: "dockerfile", factKind: "dockerfile", keyAttr: "correlation_key", evidenceKey: "image",
			expectKind: "edge", keyPrimary: "repo-a:service-a", keySibling: "repo-b:service-b",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "docker_compose", factKind: "docker_compose", keyAttr: "correlation_key", evidenceKey: "service",
			expectKind: "edge", keyPrimary: "repo-a:web", keySibling: "repo-b:worker",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "github_actions", factKind: "github_actions", keyAttr: "correlation_key", evidenceKey: "repository",
			expectKind: "edge", keyPrimary: "repo-a:api", keySibling: "repo-b:billing",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "jenkins", factKind: "jenkins", keyAttr: "correlation_key", evidenceKey: "repository",
			expectKind: "edge", keyPrimary: "repo-a:payments", keySibling: "repo-b:ledger",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "helm", factKind: "helm", keyAttr: "correlation_key", evidenceKey: "release",
			expectKind: "edge", keyPrimary: "repo-a:orders", keySibling: "repo-b:shipping",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "argocd", factKind: "argocd", keyAttr: "correlation_key", evidenceKey: "application",
			expectKind: "edge", keyPrimary: "repo-a:storefront", keySibling: "repo-b:catalog",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "kustomize", factKind: "kustomize", keyAttr: "correlation_key", evidenceKey: "resource",
			expectKind: "edge", keyPrimary: "repo-a:auth", keySibling: "repo-b:gateway",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "terraform_config", factKind: "terraform_config", keyAttr: "correlation_key", evidenceKey: "module",
			expectKind: "edge", keyPrimary: "repo-a:network", keySibling: "repo-b:database",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-infra-a", deploySibling: "repo-infra-b",
		},
		{
			name: "terragrunt", factKind: "terragrunt", keyAttr: "correlation_key", evidenceKey: "config_path",
			expectKind: "edge", keyPrimary: "repo-a:live-prod", keySibling: "repo-b:live-stage",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-infra-a", deploySibling: "repo-infra-b",
		},
		{
			name: "ansible", factKind: "ansible", keyAttr: "correlation_key", evidenceKey: "role",
			expectKind: "edge", keyPrimary: "repo-a:nginx", keySibling: "repo-b:postgres",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-ops-a", deploySibling: "repo-ops-b",
		},
		{
			name: "cloudformation", factKind: "cloudformation", keyAttr: "correlation_key", evidenceKey: "stack",
			expectKind: "edge", keyPrimary: "repo-a:edge-stack", keySibling: "repo-b:worker-stack",
			repoPrimary: "repo-a", repoSibling: "repo-b", deployPrimary: "repo-deploy-a", deploySibling: "repo-deploy-b",
		},
		{
			name: "terraform_config_state_drift", factKind: "terraform_drift_address", keyAttr: "resource_address",
			expectKind: "finding", keyPrimary: "aws_s3_bucket.logs", keySibling: "aws_s3_bucket.audit",
			driftOrFindAttr: "drift_kind", driftOrFindVal: "added_in_state",
		},
		{
			name: "aws_cloud_runtime_drift", factKind: "aws_cloud_resource_arn", keyAttr: "arn",
			expectKind:      "finding",
			keyPrimary:      "arn:aws:ec2:us-east-1:123456789012:instance/i-primary",
			keySibling:      "arn:aws:ec2:us-east-1:123456789012:instance/i-sibling",
			driftOrFindAttr: "finding_kind", driftOrFindVal: "orphaned_cloud_resource",
		},
		{
			name: "multi_cloud_runtime_drift", factKind: "cloud_resource_uid", keyAttr: "cloud_resource_uid",
			expectKind:      "finding",
			keyPrimary:      "cloud:gcp:proj-1:us-central1:gce_instance:inst-primary",
			keySibling:      "cloud:gcp:proj-1:us-central1:gce_instance:inst-sibling",
			driftOrFindAttr: "finding_kind", driftOrFindVal: "orphaned_cloud_resource",
		},
	}
}

func appendFirstPartyPacksToCorpus(repoRoot string, corpus *correlationDSLCorpus) error {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root for first-party packs: %w", err)
	}
	packsDir := filepath.Join(absRoot, "go", "internal", "correlation", "rules", "packs")
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return fmt.Errorf("read first-party correlation packs dir %s: %w", packsDir, err)
	}

	var diskNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		diskNames = append(diskNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(diskNames)

	specs := firstPartyConformanceSpecs()
	specNames := make([]string, len(specs))
	for i, spec := range specs {
		specNames[i] = spec.name
	}
	slices.Sort(specNames)
	if !slices.Equal(diskNames, specNames) {
		return fmt.Errorf(
			"first-party correlation packs on disk (%v) do not match conformance specs (%v)",
			diskNames,
			specNames,
		)
	}

	for _, spec := range specs {
		packPath, _, err := readFirstPartyPackFile(packsDir, spec.name)
		if err != nil {
			return err
		}
		fp := firstPartyCorpusForSpec(packPath, spec)
		corpus.ValidPacks = append(corpus.ValidPacks, fp.ValidPacks...)
		corpus.Positive = append(corpus.Positive, fp.Positive...)
		corpus.Negative = append(corpus.Negative, fp.Negative...)
		corpus.Ambiguous = append(corpus.Ambiguous, fp.Ambiguous...)
		corpus.Retraction = append(corpus.Retraction, fp.Retraction...)
	}
	return nil
}

func firstPartyCorpusForSpec(packPath string, spec firstPartyConformanceSpec) correlationDSLCorpus {
	makeAttrs := func(key, repoID, deployRepoID string, meetsConf bool, evType string) map[string]any {
		attrs := map[string]any{
			spec.keyAttr:       key,
			"evidence_type":    evType,
			"meets_confidence": meetsConf,
		}
		if spec.evidenceKey != "" {
			attrs["evidence_key"] = spec.evidenceKey
		}
		if repoID != "" {
			attrs["repo_id"] = repoID
		}
		if deployRepoID != "" {
			attrs["deployment_repo_id"] = deployRepoID
		}
		if spec.driftOrFindAttr != "" {
			attrs[spec.driftOrFindAttr] = spec.driftOrFindVal
		}
		for k, v := range spec.extraAttrs {
			attrs[k] = v
		}
		return attrs
	}

	positiveFact := correlationDSLFact{
		ID:         "fact-1",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, true, spec.factKind),
	}
	siblingFact := correlationDSLFact{
		ID:         "fact-2",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keySibling, spec.repoSibling, spec.deploySibling, true, spec.factKind),
	}
	competingFact := correlationDSLFact{
		ID:         "fact-competing",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deploySibling, true, spec.factKind),
	}
	lowConfFact := correlationDSLFact{
		ID:         "fact-low-conf",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, false, spec.factKind),
	}
	wrongTypeFact := correlationDSLFact{
		ID:         "fact-wrong-type",
		Kind:       spec.factKind,
		ScopeID:    correlationDSLWriterScope,
		Attributes: makeAttrs(spec.keyPrimary, spec.repoPrimary, spec.deployPrimary, true, "wrong_evidence_type"),
	}
	staleFact := positiveFact
	staleFact.ID = "fact-stale"
	staleFact.Stale = true

	tombstoneFact := positiveFact
	tombstoneFact.Tombstone = true

	return correlationDSLCorpus{
		SchemaVersion: 1,
		ValidPacks:    []string{packPath},
		Positive: []correlationDSLCase{{
			ID:                spec.name + "-positive",
			Pack:              packPath,
			Facts:             []correlationDSLFact{positiveFact},
			ExpectIntentKinds: []string{spec.expectKind, "admission_decision"},
			ExpectTruthLevel:  "derived",
		}},
		Negative: []correlationDSLCase{
			{
				ID:          spec.name + "-negative-low-confidence",
				Pack:        packPath,
				Facts:       []correlationDSLFact{lowConfFact},
				ExpectState: "rejected",
			},
			{
				ID:          spec.name + "-negative-wrong-evidence-type",
				Pack:        packPath,
				Facts:       []correlationDSLFact{wrongTypeFact},
				ExpectState: "rejected",
			},
			{
				ID:          spec.name + "-negative-stale",
				Pack:        packPath,
				Facts:       []correlationDSLFact{staleFact},
				ExpectState: "stale",
			},
		},
		Ambiguous: []correlationDSLCase{{
			ID:           spec.name + "-ambiguous-tied-subject",
			Pack:         packPath,
			Facts:        []correlationDSLFact{positiveFact, competingFact},
			ExpectReason: "tied_confidence",
		}},
		Retraction: []correlationDSLRetract{{
			ID:                    spec.name + "-retraction-sibling",
			Pack:                  packPath,
			InitialFacts:          []correlationDSLFact{positiveFact, siblingFact},
			RemainingFacts:        []correlationDSLFact{tombstoneFact, siblingFact},
			RetractLeftID:         positiveFact.ID,
			SiblingLeftID:         siblingFact.ID,
			ExpectedRetractedKeys: []string{firstPartyStableID(spec.name, positiveFact.ID, spec.keyPrimary)},
		}},
	}
}

func readFirstPartyPackFile(packsDir, name string) (string, []byte, error) {
	packPath := filepath.Join(packsDir, name+".yaml")
	// #nosec G304 -- reads repo-local embedded first-party correlation pack YAML by validated pack name.
	raw, err := os.ReadFile(packPath)
	if err != nil {
		return "", nil, fmt.Errorf("read first-party pack %q: %w", name, err)
	}
	return packPath, raw, nil
}

func firstPartyStableID(namespace string, parts ...string) string {
	h := sha256.New()
	h.Write([]byte(namespace))
	for _, p := range parts {
		h.Write([]byte("\x1f" + strconv.Itoa(len(p)) + ":"))
		h.Write([]byte(p))
	}
	return namespace + ":" + hex.EncodeToString(h.Sum(nil))[:32]
}
