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

// payloadSchema is the slice of one pinned payload schema the pins read.
type payloadSchema struct {
	Required             []string `json:"required"`
	AdditionalProperties *bool    `json:"additionalProperties"`
	Properties           map[string]struct {
		Type json.RawMessage `json:"type"`
	} `json:"properties"`
}

// decodeSchema returns the pinned factschema module's payload schema for
// kind, and false when the module ships no schema for it.
func decodeSchema(t *testing.T, kind string) (payloadSchema, bool) {
	t.Helper()
	raw, ok := factschema.SchemaBytes(kind)
	if !ok {
		return payloadSchema{}, false
	}
	var schema payloadSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("decode %s schema: %v", kind, err)
	}
	return schema, true
}

// schemaFields returns the top-level properties of the pinned factschema
// module's payload schema for kind, and false when the module ships no
// schema for it. A property whose type list admits null is nullable.
func schemaFields(t *testing.T, kind string) (map[string]schemaField, bool) {
	t.Helper()
	schema, ok := decodeSchema(t, kind)
	if !ok {
		return nil, false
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

// serviceKeyUndeclaredExceptions names the carried kinds whose schema does
// not declare their service key, with the reason the key is still present.
// aws_relationship is the only one: factschema.EncodeAWSRelationship
// flattens Relationship.Attributes into the top level
// (mergeUnknownPayloadKeys), the collector puts service_kind there, and the
// schema admits it through additionalProperties. relationship_golden_test.go
// proves the collector's own relationship payloads keep service_kind at the
// top level, and the live carry tests read them through the SQL reader.
var serviceKeyUndeclaredExceptions = map[string]string{
	"aws_relationship": "service_kind is a top-level additional property stamped by the collector through EncodeAWSRelationship",
}

// TestCarryableKindsDeclareServiceKeyAndRegion pins every carried kind to its
// payload contract. The schema must declare the service key the reader
// filters on; the aws_* schemas keep it optional, and a row without it never
// matches a slice, so it is not carried. The one named exception is
// aws_relationship, whose schema leaves service_kind to additionalProperties.
// Every carried kind's schema, the exception included, must require a
// non-null region: a kind whose region is missing, optional, or nullable
// cannot be matched to the failed region in a multi-region activation, so it
// must be excluded rather than guessed.
func TestCarryableKindsDeclareServiceKeyAndRegion(t *testing.T) {
	t.Parallel()
	if len(serviceKeyUndeclaredExceptions) != 1 {
		t.Fatalf("service-key exceptions = %v, want only aws_relationship", serviceKeyUndeclaredExceptions)
	}
	for kind, rule := range kindRules {
		if rule.soleLoaderService != "" {
			if rule.key != "" {
				t.Errorf("sole-loader-only kind %q must not also set payload service key %q", kind, rule.key)
			}
			if _, ok := decodeSchema(t, kind); !ok {
				t.Errorf("sole-loader-only kind %q has no schema in the pinned factschema module", kind)
			}
			continue
		}
		if rule.key == "" {
			continue
		}
		schema, ok := decodeSchema(t, kind)
		if !ok {
			t.Errorf("carryable kind %q has no schema in the pinned factschema module", kind)
			continue
		}
		fields, _ := schemaFields(t, kind)
		_, declared := fields[string(rule.key)]
		if _, excepted := serviceKeyUndeclaredExceptions[kind]; excepted {
			if declared {
				t.Errorf("carryable kind %q now declares %q; drop its service-key exception", kind, rule.key)
			}
			if schema.AdditionalProperties == nil || !*schema.AdditionalProperties {
				t.Errorf("carryable kind %q: schema no longer admits additional properties, so %q cannot ride at the top level", kind, rule.key)
			}
		} else if !declared {
			t.Errorf("carryable kind %q: schema declares no %q property", kind, rule.key)
		}
		if region, declared := fields[regionField]; !declared || !region.required || region.nullable {
			t.Errorf("carryable kind %q: schema must require a non-null %q (declared=%v required=%v nullable=%v)",
				kind, regionField, declared, region.required, region.nullable)
		}
	}
	for kind := range serviceKeyUndeclaredExceptions {
		if rule := kindRules[kind]; rule.key == "" {
			t.Errorf("service-key exception %q is not a carried kind", kind)
		}
	}
}

// TestTrustedAdvisorKindsAreExcludedForTheirRegionAndServiceShape pins the
// sole-loader-only classification of the account-global Trusted Advisor kinds
// (#12469 K2/K3, #12482): their schemas declare no loader service field
// (aws_service names the checked service) and only an optional, nullable
// region, so they stay excluded on non-sole-loader claims and carry only when
// attributes.claim_regions proves trustedadvisor was the sole loader.
func TestTrustedAdvisorKindsAreExcludedForTheirRegionAndServiceShape(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"cloud_trusted_advisor_check", "cloud_trusted_advisor_resource"} {
		rule := kindRules[kind]
		if rule.key != "" || rule.soleLoaderService != ServiceTrustedAdvisor || rule.exclusion != exclusionTrustedAdvisorRegion {
			t.Errorf("kind %q rule = %+v, want soleLoaderService=%q with exclusionTrustedAdvisorRegion", kind, rule, ServiceTrustedAdvisor)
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
			t.Errorf("kind %q now requires a non-null region; revisit its sole-loader-only classification", kind)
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
		"aws_warning", "aws_tag_observation", "aws_ssm_host_application", "aws_ssm_host_platform",
		"cloud_trusted_advisor_check", "cloud_trusted_advisor_resource",
	} {
		if rule, ok := kindRules[kind]; !ok || rule.key != "" {
			t.Errorf("kind %q must be classified as excluded, got %+v (present=%v)", kind, rule, ok)
		}
	}
	// The SSM host kinds are emitted by the live claim path but excluded for
	// reducer/ssmhost's per-host supersession (eshu-hq/eshu#12586).
	for _, kind := range []string{"aws_ssm_host_application", "aws_ssm_host_platform"} {
		if rule := kindRules[kind]; rule.exclusion != exclusionSSMHostSupersession {
			t.Errorf("kind %q exclusion = %q, want exclusionSSMHostSupersession", kind, rule.exclusion)
		}
	}
	for kind, key := range map[string]ServiceKey{
		"aws_resource":                         ServiceKeyServiceKind,
		"aws_relationship":                     ServiceKeyServiceKind,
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
// for a permanently excluded kind and exposes both standard payload-keyed and
// sole-loader-only fixed-service selectors deterministically sorted.
func TestSelectorsListOnlyCarryableKindsSorted(t *testing.T) {
	t.Parallel()
	selectors := Selectors()
	if len(selectors) == 0 {
		t.Fatal("Selectors() is empty")
	}
	for i, selector := range selectors {
		rule, ok := kindRules[selector.FactKind]
		if !ok || (rule.key == "" && rule.soleLoaderService == "") {
			t.Errorf("selector %q is not a carryable kind", selector.FactKind)
		}
		if selector.ServiceKeyField != string(rule.key) || selector.FixedService != rule.soleLoaderService {
			t.Errorf("selector %q = %+v, want key=%q fixedService=%q", selector.FactKind, selector, rule.key, rule.soleLoaderService)
		}
		if i > 0 && selectors[i-1].FactKind >= selector.FactKind {
			t.Errorf("selectors not strictly sorted at %d: %q then %q", i, selectors[i-1].FactKind, selector.FactKind)
		}
	}
}
