// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	packcontract "github.com/eshu-hq/eshu/go/tools/internal/correlation/pack/contract"
	"github.com/eshu-hq/eshu/go/tools/internal/reporoot"
)

func strPtr(s string) *string     { return &s }
func intPtr(i int) *int           { return &i }
func floatPtr(f float64) *float64 { return &f }

func writeSchema(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatalf("write schema %s: %v", name, err)
	}
}

func baseFixture(t *testing.T) (packcontract.DiscoveredPack, packcontract.ValidateOptions) {
	t.Helper()
	schemaDir := t.TempDir()
	writeSchema(t, schemaDir, "ec2_instance_posture.v1.schema.json", `{
		"type": "object",
		"properties": {
			"arn": {"type": ["string", "null"]},
			"instance_profile_arn": {"type": ["string", "null"]},
			"tags": {"type": ["object", "null"], "additionalProperties": {"type": "string"}},
			"block_devices": {
				"type": ["array", "null"],
				"items": {
					"type": "object",
					"properties": {
						"encrypted": {"type": ["boolean", "null"]},
						"volume_id": {"type": ["string", "null"]}
					}
				}
			}
		}
	}`)
	writeSchema(t, schemaDir, "aws_iam_instance_profile.v1.schema.json", `{
		"type": "object",
		"properties": {
			"profile_arn": {"type": "string"},
			"role_arns": {"type": ["array", "null"], "items": {"type": "string"}}
		}
	}`)
	writeSchema(t, schemaDir, "semantic.code_hint.v1.schema.json", `{
		"type": "object",
		"properties": {
			"symbol_uid": {"type": "string"}
		}
	}`)

	p := pack.Pack{
		APIVersion:   pack.APIVersion,
		Metadata:     pack.Metadata{Name: "ec2_uses_profile", Version: "1.0.0", Domain: "ec2_uses_profile_materialization"},
		TiePolicy:    pack.TieAbstainAmbiguous,
		TruthCeiling: pack.TruthLevelDerived,
		Limits: pack.Limits{
			MaxRules: 16, MaxMatches: 4, MaxForEach: 16, MaxIntents: 1000, MaxExpressionDepth: 6, MaxInputFacts: 10000,
		},
		Inputs: []pack.Input{
			{Name: "instances", FactKind: "ec2_instance_posture", SchemaVersion: "1.0.0"},
			{Name: "profiles", FactKind: "aws_iam_instance_profile", SchemaVersion: "1.0.0"},
		},
		Indexes: []pack.Index{
			{Name: "profiles_by_arn", Rule: "extract-profile-arn", ConflictPolicy: pack.ConflictMarkAmbiguous},
		},
		Rules: []pack.Rule{
			{Name: "extract-instance-profile-arn", Kind: pack.RuleKindExtractKey, Input: "instances", Key: &pack.Expr{Ref: "fact.attributes.instance_profile_arn"}},
			{Name: "extract-profile-arn", Kind: pack.RuleKindExtractKey, Input: "profiles", Key: &pack.Expr{Ref: "fact.attributes.profile_arn"}},
			{Name: "match-instance-profile", Kind: pack.RuleKindMatch, Left: "extract-instance-profile-arn", Index: "profiles_by_arn", MaxMatches: intPtr(2)},
			{
				Name: "admit-uses-profile", Kind: pack.RuleKindAdmit, Match: "match-instance-profile",
				When: &pack.Predicate{
					Op:    pack.PredEquals,
					Left:  &pack.Expr{Ref: "key"},
					Right: &pack.Expr{Ref: "right.attributes.profile_arn"},
				},
				Confidence: floatPtr(0.95), MinConfidence: floatPtr(0.9),
			},
			{Name: "derive-uses-profile", Kind: pack.RuleKindDerive, From: "admit-uses-profile", Emit: []string{"uses-profile-edge"}},
			{
				Name: "explain-uses-profile", Kind: pack.RuleKindExplain, For: "admit-uses-profile",
				Message: "instance references profile",
				Fields:  map[string]pack.Expr{"instance_arn": {Ref: "left.attributes.arn"}},
			},
		},
		Outputs: []pack.Output{
			{
				Name: "uses-profile-edge", Kind: pack.OutputEdge, Label: "USES_PROFILE",
				From: &pack.Expr{Ref: "left.attributes.arn"}, To: &pack.Expr{Ref: "right.attributes.profile_arn"},
				TruthLevel: pack.TruthLevelDerived,
			},
		},
		Retraction: pack.Retraction{
			Key: &pack.Expr{StableID: &pack.StableID{Namespace: "ec2_uses_profile", Parts: []pack.Expr{{Ref: "left.attributes.arn"}}}},
		},
	}

	opts := packcontract.ValidateOptions{
		SchemaDir: schemaDir,
		FactKinds: map[string]packcontract.FactKindInfo{
			"ec2_instance_posture": {
				Kind: "ec2_instance_posture", FamilyID: "ec2_instance_posture", SchemaVersion: "1.4.0",
				TruthProfile:  facts.FactKindTruthProviderGated,
				PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/ec2_instance_posture.v1.schema.json",
			},
			"aws_iam_instance_profile": {
				Kind: "aws_iam_instance_profile", FamilyID: "secrets_iam", SchemaVersion: "1.0.0",
				TruthProfile:  facts.FactKindTruthProviderGated,
				PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_iam_instance_profile.v1.schema.json",
			},
			"semantic.code_hint": {
				Kind: "semantic.code_hint", FamilyID: "semantic", SchemaVersion: "1.0.0",
				TruthProfile:  facts.FactKindTruthOptionalSemantic,
				PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/semantic.code_hint.v1.schema.json",
			},
			"file": {
				Kind: "file", FamilyID: "code", AdmissionExempt: true,
				TruthProfile: facts.FactKindTruthDeterministic,
			},
			"aws_tag_observation": {
				Kind: "aws_tag_observation", FamilyID: "aws", SchemaVersion: "1.0.0",
				TruthProfile: facts.FactKindTruthProviderGated,
			},
		},
	}
	return packcontract.DiscoveredPack{RelPath: "packs/ec2_uses_profile.yaml", Pack: p}, opts
}

func TestValidatePacksBaselinePasses(t *testing.T) {
	t.Parallel()

	dp, opts := baseFixture(t)
	violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
	if err != nil {
		t.Fatalf("ValidatePacks() error = %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("ValidatePacks() violations = %v, want none", violations)
	}
}

func TestValidatePacksRegistryAndSchemaVersionChecks(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		mutate   func(*pack.Pack)
		wantKind string
		wantMsg  string
	}{
		{
			name:     "unknown fact_kind fails closed",
			mutate:   func(p *pack.Pack) { p.Inputs[0].FactKind = "aws_ec2_instance_typo" },
			wantKind: "unknown_fact_kind",
			wantMsg:  "aws_ec2_instance_typo",
		},
		{
			name:     "major schema_version mismatch fails closed",
			mutate:   func(p *pack.Pack) { p.Inputs[0].SchemaVersion = "2.0.0" },
			wantKind: "incompatible_schema_version",
			wantMsg:  "incompatible major",
		},
		{
			name:     "minor schema_version ahead of registry fails closed",
			mutate:   func(p *pack.Pack) { p.Inputs[1].SchemaVersion = "1.1.0" },
			wantKind: "incompatible_schema_version",
			wantMsg:  "exceeds registered supported version",
		},
		{
			name: "schema_version on admission-exempt kind fails closed",
			mutate: func(p *pack.Pack) {
				p.Inputs = append(p.Inputs, pack.Input{Name: "files", FactKind: "file", SchemaVersion: "1.0.0"})
			},
			wantKind: "incompatible_schema_version",
			wantMsg:  "admission-exempt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dp, opts := baseFixture(t)
			tc.mutate(&dp.Pack)
			violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
			if err != nil {
				t.Fatalf("ValidatePacks() error = %v", err)
			}
			found := false
			for _, v := range violations {
				if v.Kind == tc.wantKind && strings.Contains(v.Message, tc.wantMsg) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("violations = %v, want kind=%q containing %q", violations, tc.wantKind, tc.wantMsg)
			}
		})
	}
}

func TestValidatePacksPayloadFieldPaths(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		mutate   func(*pack.Pack)
		wantKind string
		wantMsg  string
	}{
		{
			name: "typo in extract_key",
			mutate: func(p *pack.Pack) {
				p.Rules[0].Key = &pack.Expr{Ref: "fact.attributes.instance_profile_arn_typo"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "instance_profile_arn_typo",
		},
		{
			name: "typo in when predicate",
			mutate: func(p *pack.Pack) {
				p.Rules[3].When.Right = &pack.Expr{Ref: "right.attributes.profile_arn_typo"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "profile_arn_typo",
		},
		{
			name: "typo in group_by",
			mutate: func(p *pack.Pack) {
				p.Rules[3].GroupBy = &pack.Expr{Ref: "left.attributes.bogus_group"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "bogus_group",
		},
		{
			name: "typo in derive output from",
			mutate: func(p *pack.Pack) {
				p.Outputs[0].From = &pack.Expr{Ref: "left.attributes.arn_typo"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "arn_typo",
		},
		{
			name: "typo in explain field",
			mutate: func(p *pack.Pack) {
				p.Rules[5].Fields["bad"] = pack.Expr{Ref: "left.attributes.bad_explain_field"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "bad_explain_field",
		},
		{
			name: "typo in retraction.key",
			mutate: func(p *pack.Pack) {
				p.Retraction.Key = &pack.Expr{Ref: "left.attributes.retraction_typo"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "retraction_typo",
		},
		{
			name: "typo in for_each element field",
			mutate: func(p *pack.Pack) {
				p.Rules[0].ForEach = &pack.ForEach{Path: "fact.attributes.block_devices", As: "dev", Max: 4}
				p.Rules[0].Key = &pack.Expr{Ref: "dev.kms_key_id"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "kms_key_id",
		},
		{
			name: "for_each over non-array field fails closed",
			mutate: func(p *pack.Pack) {
				p.Rules[0].ForEach = &pack.ForEach{Path: "fact.attributes.arn", As: "x", Max: 4}
				p.Rules[0].Key = &pack.Expr{Ref: "x"}
			},
			wantKind: "invalid_payload_field_path",
			wantMsg:  "not an array",
		},
		{
			name: "typo in aggregate element predicate",
			mutate: func(p *pack.Pack) {
				p.Rules[3].When = &pack.Predicate{
					Op: pack.PredAggregate, Over: "left.attributes.block_devices", As: "dev", Mode: pack.AggregateAll, Max: 4,
					Of: []pack.Predicate{{Op: pack.PredExists, Left: &pack.Expr{Ref: "dev.missing_prop"}}},
				}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "missing_prop",
		},
		{
			name: "descending into primitive array item fails closed",
			mutate: func(p *pack.Pack) {
				p.Rules[1].ForEach = &pack.ForEach{Path: "fact.attributes.role_arns", As: "role", Max: 4}
				p.Rules[1].Key = &pack.Expr{Ref: "role.arn"}
			},
			wantKind: "undeclared_payload_field",
			wantMsg:  "non-object",
		},
		{
			name: "reading attributes on kind without payload_schema fails closed",
			mutate: func(p *pack.Pack) {
				p.Inputs[0].FactKind = "aws_tag_observation"
			},
			wantKind: "missing_payload_schema",
			wantMsg:  "no registered payload_schema",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dp, opts := baseFixture(t)
			tc.mutate(&dp.Pack)
			violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
			if err != nil {
				t.Fatalf("ValidatePacks() error = %v", err)
			}
			found := false
			for _, v := range violations {
				if v.Kind == tc.wantKind && strings.Contains(v.Message, tc.wantMsg) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("violations = %v, want kind=%q containing %q", violations, tc.wantKind, tc.wantMsg)
			}
		})
	}

	t.Run("valid nested array element and map additionalProperties pass", func(t *testing.T) {
		t.Parallel()
		dp, opts := baseFixture(t)
		dp.Pack.Rules[0].ForEach = &pack.ForEach{Path: "fact.attributes.block_devices", As: "dev", Max: 4}
		dp.Pack.Rules[0].Key = &pack.Expr{Ref: "dev.volume_id"}
		dp.Pack.Rules[5].Fields["env_tag"] = pack.Expr{Ref: "left.attributes.tags.env"}
		violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
		if err != nil {
			t.Fatalf("ValidatePacks() error = %v", err)
		}
		if len(violations) != 0 {
			t.Fatalf("valid nested/map paths produced violations: %v", violations)
		}
	})
}

func TestValidatePacksGraphLabelsIdentityKeysEdgesAndTruthCeiling(t *testing.T) {
	t.Parallel()

	addOutput := func(p *pack.Pack, o pack.Output) {
		p.Outputs = append(p.Outputs, o)
		p.Rules[4].Emit = append(p.Rules[4].Emit, o.Name)
	}

	cases := []struct {
		name     string
		mutate   func(*pack.Pack)
		wantKind string
		wantMsg  string
	}{
		{
			name: "unregistered node label fails closed",
			mutate: func(p *pack.Pack) {
				addOutput(p, pack.Output{Name: "bad-node", Kind: pack.OutputNode, Label: "NotARegisteredLabel", ID: &pack.Expr{Ref: "left.attributes.arn"}})
			},
			wantKind: "unregistered_node_label",
			wantMsg:  "NotARegisteredLabel",
		},
		{
			name: "unregistered node_properties label fails closed",
			mutate: func(p *pack.Pack) {
				addOutput(p, pack.Output{
					Name: "bad-np", Kind: pack.OutputNodeProperties, Label: "PhantomNode",
					ID: &pack.Expr{Ref: "left.attributes.arn"}, Properties: map[string]pack.Expr{"k": {Literal: strPtr("v")}},
				})
			},
			wantKind: "unregistered_node_label",
			wantMsg:  "PhantomNode",
		},
		{
			name: "default uid on non-UID label Repository fails closed",
			mutate: func(p *pack.Pack) {
				addOutput(p, pack.Output{Name: "repo-node", Kind: pack.OutputNode, Label: "Repository", ID: &pack.Expr{Ref: "left.attributes.arn"}})
			},
			wantKind: "invalid_identity_keys",
			wantMsg:  "Repository",
		},
		{
			name: "partial composite key on Function fails closed",
			mutate: func(p *pack.Pack) {
				addOutput(p, pack.Output{
					Name: "fn-partial", Kind: pack.OutputNode, Label: "Function",
					IdentityKeys: []string{"name", "path"},
					ID:           &pack.Expr{Ref: "left.attributes.arn"},
					Properties:   map[string]pack.Expr{"name": {Literal: strPtr("f")}, "path": {Literal: strPtr("a.go")}},
				})
			},
			wantKind: "invalid_identity_keys",
			wantMsg:  "Function",
		},
		{
			name: "cross-group union on Repository fails closed",
			mutate: func(p *pack.Pack) {
				addOutput(p, pack.Output{
					Name: "repo-mix", Kind: pack.OutputNode, Label: "Repository",
					IdentityKeys: []string{"id", "path"},
					ID:           &pack.Expr{Ref: "left.attributes.arn"},
					Properties:   map[string]pack.Expr{"id": {Literal: strPtr("r1")}, "path": {Literal: strPtr("/r1")}},
				})
			},
			wantKind: "invalid_identity_keys",
			wantMsg:  "Repository",
		},
		{
			name:     "unregistered edge type fails closed",
			mutate:   func(p *pack.Pack) { p.Outputs[0].Label = "USES_INSTANCE_PROFILE" },
			wantKind: "unregistered_edge_type",
			wantMsg:  "USES_INSTANCE_PROFILE",
		},
		{
			name: "optional_semantic input forbids derived truth_ceiling",
			mutate: func(p *pack.Pack) {
				p.Inputs = append(p.Inputs, pack.Input{Name: "hints", FactKind: "semantic.code_hint", SchemaVersion: "1.0.0"})
			},
			wantKind: "truth_ceiling",
			wantMsg:  "optional_semantic",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dp, opts := baseFixture(t)
			tc.mutate(&dp.Pack)
			violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
			if err != nil {
				t.Fatalf("ValidatePacks() error = %v", err)
			}
			found := false
			for _, v := range violations {
				if v.Kind == tc.wantKind && strings.Contains(v.Message, tc.wantMsg) {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("violations = %v, want kind=%q containing %q", violations, tc.wantKind, tc.wantMsg)
			}
		})
	}

	t.Run("complete composite identity key group and partial truth_ceiling for optional_semantic pass", func(t *testing.T) {
		t.Parallel()
		dp, opts := baseFixture(t)
		dp.Pack.TruthCeiling = pack.TruthLevelPartial
		dp.Pack.Outputs[0].TruthLevel = pack.TruthLevelPartial
		dp.Pack.Inputs = append(dp.Pack.Inputs, pack.Input{Name: "hints", FactKind: "semantic.code_hint", SchemaVersion: "1.0.0"})
		addOutput(&dp.Pack, pack.Output{
			Name: "fn-node", Kind: pack.OutputNode, Label: "Function",
			IdentityKeys: []string{"name", "path", "line_number"},
			ID:           &pack.Expr{Ref: "left.attributes.arn"},
			Properties: map[string]pack.Expr{
				"name":        {Literal: strPtr("f")},
				"path":        {Literal: strPtr("a.go")},
				"line_number": {Literal: strPtr("1")},
			},
			TruthLevel: pack.TruthLevelPartial,
		})
		addOutput(&dp.Pack, pack.Output{
			Name: "repo-props", Kind: pack.OutputNodeProperties, Label: "Repository",
			IdentityKeys: []string{"id"},
			ID:           &pack.Expr{Ref: "left.attributes.arn"},
			Properties:   map[string]pack.Expr{"k": {Literal: strPtr("v")}},
			TruthLevel:   pack.TruthLevelPartial,
		})
		violations, err := packcontract.ValidatePacks([]packcontract.DiscoveredPack{dp}, opts)
		if err != nil {
			t.Fatalf("ValidatePacks() error = %v", err)
		}
		if len(violations) != 0 {
			t.Fatalf("valid composite keys & partial truth ceiling produced violations: %v", violations)
		}
	})
}

func TestBundledPacksAndSyntheticTestdataProof(t *testing.T) {
	t.Parallel()

	root := reporoot.MustRoot()
	factKinds, err := packcontract.LoadRegistryYAML(filepath.Join(root, "specs", "fact-kind-registry.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadRegistryYAML() error = %v", err)
	}

	bundled, err := packcontract.DiscoverPacks(root, "")
	if err != nil {
		t.Fatalf("DiscoverPacks(bundled) error = %v", err)
	}
	if len(bundled) == 0 {
		t.Fatal("DiscoverPacks(bundled) returned 0 packs; expected at least s3_logs_to.yaml")
	}
	nodes, edges := packcontract.RetractableSurfaces(bundled)
	if !slices.Contains(edges, "LOGS_TO") {
		t.Fatalf("RetractableSurfaces(bundled) edges = %v, want LOGS_TO", edges)
	}
	_ = nodes

	// Synthetic evaluator fixtures under testdata/aws use synthetic fact kinds
	// (aws_ec2_instance, aws_iam_role) and synthetic edge types
	// (USES_INSTANCE_PROFILE); proving ValidatePacks rejects them confirms the
	// validator fails closed on real contract drift.
	testdataDir := filepath.Join(root, "go", "internal", "correlation", "pack", "testdata", "aws")
	synthetic, err := packcontract.DiscoverPacks(root, testdataDir)
	if err != nil {
		t.Fatalf("DiscoverPacks(testdata/aws) error = %v", err)
	}
	violations, err := packcontract.ValidatePacks(synthetic, packcontract.ValidateOptions{FactKinds: factKinds})
	if err != nil {
		t.Fatalf("ValidatePacks(testdata/aws) error = %v", err)
	}
	if len(violations) == 0 {
		t.Fatal("ValidatePacks(testdata/aws) reported 0 violations, want unknown_fact_kind and unregistered_edge_type failures")
	}
	foundUnknownFactKind := false
	for _, v := range violations {
		if v.Kind == "unknown_fact_kind" && v.FactKind != "" {
			foundUnknownFactKind = true
			break
		}
	}
	if !foundUnknownFactKind {
		t.Fatalf("expected unknown_fact_kind violation to populate FactKind, got %+v", violations)
	}
}

// TestDiscoverPacksSkipsRootManifestSidecar proves the rule-pack manifest that
// sits beside the pack documents is a sidecar, not a pack: discovery decodes
// the packs around it and never tries to decode manifest.yaml as a pack.
func TestDiscoverPacksSkipsRootManifestSidecar(t *testing.T) {
	t.Parallel()

	root := reporoot.MustRoot()
	raw, err := os.ReadFile(filepath.Join(root, "go", "internal", "correlation", "pack", "bundled", "aws", "s3_logs_to.yaml"))
	if err != nil {
		t.Fatalf("read bundled pack: %v", err)
	}
	dir := t.TempDir()
	manifest := "api_version: rule-pack-manifest/v1\npacks: []\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "aws"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aws", "s3_logs_to.yaml"), raw, 0o600); err != nil {
		t.Fatalf("write pack: %v", err)
	}
	found, err := packcontract.DiscoverPacks(root, dir)
	if err != nil {
		t.Fatalf("DiscoverPacks() error = %v, want the root manifest.yaml skipped", err)
	}
	if len(found) != 1 || found[0].Pack.Metadata.Name == "" {
		t.Fatalf("DiscoverPacks() = %d packs, want exactly the one pack beside the manifest", len(found))
	}
	// A nested file named manifest.yaml is not the sidecar: it is still
	// decoded as a pack and rejected.
	if err := os.WriteFile(filepath.Join(dir, "aws", "manifest.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write nested manifest: %v", err)
	}
	if _, err := packcontract.DiscoverPacks(root, dir); err == nil {
		t.Fatal("DiscoverPacks() accepted a nested manifest.yaml as a pack, want a decode error")
	}
}
