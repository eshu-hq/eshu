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

// schemaProperties returns the top-level property names of the pinned
// factschema module's payload schema for kind, and false when the module
// ships no schema for it.
func schemaProperties(t *testing.T, kind string) (map[string]struct{}, bool) {
	t.Helper()
	raw, ok := factschema.SchemaBytes(kind)
	if !ok {
		return nil, false
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode %s schema: %v", kind, err)
	}
	props := make(map[string]struct{}, len(schema.Properties))
	for name := range schema.Properties {
		props[name] = struct{}{}
	}
	return props, true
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
// payload contract: the schema must declare the service key the reader filters
// on and a region, because a kind without a region cannot be matched to the
// failed region in a multi-region activation and must not be guessed.
func TestCarryableKindsDeclareServiceKeyAndRegion(t *testing.T) {
	t.Parallel()
	registry := awsRegistryKinds(t)
	for kind, rule := range kindRules {
		if rule.key == "" {
			continue
		}
		props, ok := schemaProperties(t, kind)
		if !ok {
			if slices.Contains(registry, kind) {
				t.Errorf("carryable registry kind %q has no schema in the pinned factschema module", kind)
				continue
			}
			if !rule.outsideCoreRegistry {
				t.Errorf("carryable kind %q has no pinned schema and is not marked outsideCoreRegistry", kind)
			}
			continue
		}
		if rule.outsideCoreRegistry {
			t.Errorf("kind %q is marked outsideCoreRegistry but the pinned factschema now ships its schema; drop the mark so the schema pin applies", kind)
		}
		if _, ok := props[string(rule.key)]; !ok {
			t.Errorf("carryable kind %q: schema declares no %q property", kind, rule.key)
		}
		if _, ok := props[regionField]; !ok {
			t.Errorf("carryable kind %q: schema declares no %q property", kind, regionField)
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
	for _, kind := range []string{"aws_warning", "aws_relationship", "aws_tag_observation", "aws_ssm_host_application", "aws_ssm_host_platform"} {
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
