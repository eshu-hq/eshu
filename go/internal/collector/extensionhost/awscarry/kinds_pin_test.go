// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"gopkg.in/yaml.v3"
)

// awsCollectorProducer is the producer id the fact-kind registry shards name
// for every kind the AWS component may emit.
const awsCollectorProducer = "collector-aws-cloud"

// registryShard is the slice of one generated registry kind shard this pin
// reads: the kind and the producers allowed to emit it.
type registryShard struct {
	Kind      string   `yaml:"kind"`
	Producers []string `yaml:"producers"`
}

// awsRegistryKinds returns every kind the generated fact-kind registry shards
// (specs/fact-kind-registry-contracts.d/kinds) list collector-aws-cloud as a
// producer of. It is the authoritative AWS and security-finding kind set.
func awsRegistryKinds(t *testing.T) []string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "..")
	shardRoot := filepath.Join(root, "specs", "fact-kind-registry-contracts.d", "kinds")
	var kinds []string
	err := filepath.WalkDir(shardRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var shard registryShard
		if err := yaml.Unmarshal(raw, &shard); err != nil {
			return err
		}
		if slices.Contains(shard.Producers, awsCollectorProducer) {
			kinds = append(kinds, shard.Kind)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk registry shards: %v", err)
	}
	if len(kinds) == 0 {
		t.Fatalf("no registry kinds name producer %q under %s", awsCollectorProducer, shardRoot)
	}
	slices.Sort(kinds)
	return kinds
}

// schemaField is how a payload schema declares one top-level property.
type schemaField struct {
	required bool
	nullable bool
}

// schemaFields returns the top-level properties of the pinned factschema
// module's payload schema for kind, and false when the module ships no
// schema for it. A property whose type list admits null is nullable.
func schemaFields(t *testing.T, kind string) (map[string]schemaField, bool) {
	t.Helper()
	raw, ok := factschema.SchemaBytes(kind)
	if !ok {
		return nil, false
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type json.RawMessage `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode %s schema: %v", kind, err)
	}
	fields := make(map[string]schemaField, len(schema.Properties))
	for name, property := range schema.Properties {
		var types []string
		if err := json.Unmarshal(property.Type, &types); err != nil {
			types = nil
		}
		fields[name] = schemaField{
			required: slices.Contains(schema.Required, name),
			nullable: slices.Contains(types, "null"),
		}
	}
	return fields, true
}

// TestEveryAWSRegistryKindIsClassified pins the carry classification to the
// registry: a kind newly produced by collector-aws-cloud fails this test until
// someone decides whether it is carried and by which payload field.
func TestEveryAWSRegistryKindIsClassified(t *testing.T) {
	t.Parallel()
	for _, kind := range awsRegistryKinds(t) {
		if _, ok := kindRules[kind]; !ok {
			t.Errorf("registry kind %q (producer %s) has no carry classification in kindRules", kind, awsCollectorProducer)
		}
	}
}

// TestCarryableKindsDeclareServiceKeyAndRegion pins every carried kind to its
// payload contract. The schema must declare the service key the reader
// filters on; the aws_* schemas keep it optional, and a row without it never
// matches a slice, so it is not carried. The schema must also require a
// non-null region: a kind whose region is missing, optional, or nullable
// cannot be matched to the failed region in a multi-region activation, so it
// must be excluded rather than guessed.
func TestCarryableKindsDeclareServiceKeyAndRegion(t *testing.T) {
	t.Parallel()
	for kind, rule := range kindRules {
		if rule.key == "" {
			continue
		}
		fields, ok := schemaFields(t, kind)
		if !ok {
			t.Errorf("carryable kind %q has no schema in the pinned factschema module", kind)
			continue
		}
		if _, declared := fields[string(rule.key)]; !declared {
			t.Errorf("carryable kind %q: schema declares no %q property", kind, rule.key)
		}
		if region, declared := fields[regionField]; !declared || !region.required || region.nullable {
			t.Errorf("carryable kind %q: schema must require a non-null %q (declared=%v required=%v nullable=%v)",
				kind, regionField, declared, region.required, region.nullable)
		}
	}
}

// TestTrustedAdvisorKindsAreExcludedForTheirRegionAndServiceShape pins the
// reason the account-global Trusted Advisor kinds are not carried: their
// schemas declare no loader service field (aws_service names the checked
// service) and only an optional, nullable region.
func TestTrustedAdvisorKindsAreExcludedForTheirRegionAndServiceShape(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"cloud_trusted_advisor_check", "cloud_trusted_advisor_resource"} {
		if rule := kindRules[kind]; rule.key != "" || rule.exclusion != exclusionGlobalOptionalRegion {
			t.Errorf("kind %q rule = %+v, want excluded with exclusionGlobalOptionalRegion", kind, rule)
		}
		fields, ok := schemaFields(t, kind)
		if !ok {
			t.Fatalf("kind %q has no pinned schema", kind)
		}
		for _, key := range []ServiceKey{ServiceKeyServiceKind, ServiceKeySourceService} {
			if _, declared := fields[string(key)]; declared {
				t.Errorf("kind %q now declares %q; reclassify it as carried", kind, key)
			}
		}
		if region := fields[regionField]; region.required && !region.nullable {
			t.Errorf("kind %q now requires a non-null region; revisit its exclusion", kind)
		}
	}
}

// TestExcludedKindsHaveReasons keeps every non-carried kind explained, and
// proves the warning kind and kinds without a declared service key stay out.
func TestExcludedKindsHaveReasons(t *testing.T) {
	t.Parallel()
	for kind, rule := range kindRules {
		if rule.key == "" && strings.TrimSpace(rule.exclusion) == "" {
			t.Errorf("excluded kind %q has no exclusion reason", kind)
		}
		if rule.key != "" && rule.exclusion != "" {
			t.Errorf("kind %q is both carried and excluded", kind)
		}
	}
	for _, kind := range []string{
		"aws_warning", "aws_relationship", "aws_tag_observation", "aws_ssm_host_application", "aws_ssm_host_platform",
		"cloud_trusted_advisor_check", "cloud_trusted_advisor_resource",
	} {
		if rule, ok := kindRules[kind]; !ok || rule.key != "" {
			t.Errorf("kind %q must be classified as excluded, got %+v (present=%v)", kind, rule, ok)
		}
	}
	for kind, key := range map[string]ServiceKey{
		"aws_resource":                         ServiceKeyServiceKind,
		"cloud_security_finding":               ServiceKeySourceService,
		"cloud_resource_vulnerability_posture": ServiceKeySourceService,
		"ec2_instance_posture":                 ServiceKeyServiceKind,
	} {
		if got := kindRules[kind].key; got != key {
			t.Errorf("kind %q service key = %q, want %q", kind, got, key)
		}
	}
}

// TestSelectorsListOnlyCarryableKindsSorted proves the reader query never asks
// for an excluded kind.
func TestSelectorsListOnlyCarryableKindsSorted(t *testing.T) {
	t.Parallel()
	selectors := Selectors()
	if len(selectors) == 0 {
		t.Fatal("Selectors() is empty")
	}
	for i, selector := range selectors {
		rule, ok := kindRules[selector.FactKind]
		if !ok || rule.key == "" {
			t.Errorf("selector %q is not a carryable kind", selector.FactKind)
		}
		if selector.ServiceKeyField != string(rule.key) {
			t.Errorf("selector %q key = %q, want %q", selector.FactKind, selector.ServiceKeyField, rule.key)
		}
		if i > 0 && selectors[i-1].FactKind >= selector.FactKind {
			t.Errorf("selectors not strictly sorted at %d: %q then %q", i, selectors[i-1].FactKind, selector.FactKind)
		}
	}
}
