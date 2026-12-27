// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// This file is the cross-package regression the tfstate README.md requires for
// any change to the state-side dot-path encoding rules: flattenStateAttributes
// must stay byte-identical to the HCL satellite parser's ctyValueToDriftString;
// the classifier's value-equality check depends on both sides agreeing at the
// leaf level.
//
// #5859 added a new encoding rule to flattenStateAttributes (a redaction
// marker map is treated as absent rather than recursed into) without one.
// Each test loads an eshu-collector-git-satellite recorded HCL fixture whose
// inline HCL source bytes are pinned by sha256, and compares every leaf
// against the live flattenStateAttributes on the same logical resource.
//
// Provenance note: because core is pure Go and does not link the CGO HCL
// parser in-process, the recorded payload's satellite provenance is maintained
// by re-recording with `eshu-collector-git-satellite record -file` when the
// satellite parser changes rather than re-parsing HCL inside this unit test;
// in-repo verification binds the HCL source bytes via sha256 and exercises the
// live state-side flattener (flattenStateAttributes / CoerceJSONString).

type recordedDriftHCLFixture struct {
	SourceFile   string         `json:"source_file"`
	SourceSHA256 string         `json:"source_sha256"`
	Payload      map[string]any `json:"payload"`
}

// parserConfigAttributesForTest loads one satellite-recorded HCL fixture,
// verifies its sha256 against hclBody, and returns the named resource's
// dot-path "attributes" map -- the exact shape configRowFromParserEntry copies
// onto ResourceRow.Attributes on the config side of the classifier.
func parserConfigAttributesForTest(t *testing.T, recordedPath, hclBody, resourceName string) map[string]any {
	t.Helper()
	recordedBytes, err := os.ReadFile(recordedPath)
	if err != nil {
		t.Fatalf("read %s: %v", recordedPath, err)
	}
	var fixture recordedDriftHCLFixture
	if err := json.Unmarshal(recordedBytes, &fixture); err != nil {
		t.Fatalf("unmarshal %s: %v", recordedPath, err)
	}
	sum := sha256.Sum256([]byte(hclBody))
	if got := hex.EncodeToString(sum[:]); got != fixture.SourceSHA256 {
		t.Fatalf("%s source sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -file", recordedPath, got, fixture.SourceSHA256)
	}
	rawResources, ok := fixture.Payload["terraform_resources"].([]any)
	if !ok {
		t.Fatalf("terraform_resources = %T, want []any", fixture.Payload["terraform_resources"])
	}
	for _, entry := range rawResources {
		row, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("terraform_resources entry = %T, want map[string]any", entry)
		}
		if row["name"] == resourceName {
			attrs, ok := row["attributes"].(map[string]any)
			if !ok {
				t.Fatalf("attributes for %q = %T, want map[string]any", resourceName, row["attributes"])
			}
			return attrs
		}
	}
	t.Fatalf("resource %q not found in recorded resources %#v", resourceName, rawResources)
	return nil
}

// stateAttributesForTest decodes a terraform_state_resource-shaped attributes
// JSON object and runs it through the real flattenStateAttributes, mirroring
// what stateRowFromCollectorPayload does for a genuine collector payload.
func stateAttributesForTest(t *testing.T, attributesJSON string) map[string]string {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(attributesJSON), &decoded); err != nil {
		t.Fatalf("unmarshal state attributes fixture: %v", err)
	}
	out := map[string]string{}
	flattenStateAttributes(context.Background(), nil, decoded, "", out)
	return out
}

// TestCrossPackageEncodingByteIdenticalForSharedScalarLeaves is the
// cross-package regression the README.md requires: it runs the SAME logical
// resource through the satellite-recorded HCL parser output and the real state
// flattener (flattenStateAttributes) and asserts every dot-path leaf they both
// produce is byte-identical, not merely deep-equal. classifyAttributeDrift
// (go/internal/correlation/drift/tfconfigstate/classify.go) compares
// cfgValue != stateValue with plain Go string inequality, so a single
// formatting difference on a shared leaf -- a trailing zero, a case
// difference, a quoting difference -- makes two equal declared/observed
// values classify as attribute_drift, or (less obviously) can round-trip an
// actually-different pair back to looking equal.
func TestCrossPackageEncodingByteIdenticalForSharedScalarLeaves(t *testing.T) {
	t.Parallel()

	const resourceName = "aws_instance.web"
	const hclBody = `resource "aws_instance" "web" {
  instance_type = "t3.micro"
  monitoring    = true
  ami           = "ami-0123456789abcdef0"
  ebs_block_device {
    volume_size = 100
  }
}
`
	configAttrs := parserConfigAttributesForTest(t, "testdata/drift_encoding_scalar_leaves.recorded.json", hclBody, resourceName)

	stateAttrs := stateAttributesForTest(t, `{
		"instance_type": "t3.micro",
		"monitoring": true,
		"ami": "ami-0123456789abcdef0",
		"ebs_block_device": [{"volume_size": 100}]
	}`)

	wantKeys := []string{"instance_type", "monitoring", "ami", "ebs_block_device.volume_size"}
	for _, key := range wantKeys {
		cfgValue, cfgHas := configAttrs[key]
		stateValue, stateHas := stateAttrs[key]
		if !cfgHas || !stateHas {
			t.Fatalf("key %q: cfgHas=%v stateHas=%v, want both true (config=%#v, state=%#v)",
				key, cfgHas, stateHas, configAttrs, stateAttrs)
		}
		cfgString, ok := cfgValue.(string)
		if !ok {
			t.Fatalf("config attribute %q = %T, want string (ctyValueToDriftString always returns a string)", key, cfgValue)
		}
		if cfgString != stateValue {
			t.Fatalf("cross-package encoding diverged for %q: parser (ctyValueToDriftString) = %q, "+
				"state (flattenStateAttributes/CoerceJSONString) = %q -- classifyAttributeDrift's "+
				"cfgValue != stateValue check would misfire on this leaf", key, cfgString, stateValue)
		}
	}

	if len(configAttrs) != len(wantKeys) {
		t.Fatalf("config attributes = %#v, want exactly %v (unexpected extra/missing parser-side keys)", configAttrs, wantKeys)
	}
	if len(stateAttrs) != len(wantKeys) {
		t.Fatalf("state attributes = %#v, want exactly %v (unexpected extra/missing state-side keys)", stateAttrs, wantKeys)
	}
}

// TestCrossPackageEncodingRedactionMarkerOmitsKeyOnStateSideOnly is the
// marker-specific half of the same invariant: a redaction marker can only
// ever appear on the state side (it is a runtime collector artifact, not
// something Terraform HCL source can express), so the "byte-identical"
// contract for a redacted leaf is that flattenStateAttributes omits the key
// entirely while the parser side -- given a REAL literal for the same
// attribute, since that is the only thing HCL can produce -- still emits it.
func TestCrossPackageEncodingRedactionMarkerOmitsKeyOnStateSideOnly(t *testing.T) {
	t.Parallel()

	const resourceName = "aws_instance.web"
	const hclBody = `resource "aws_instance" "web" {
  instance_type = "t3.micro"
  ami           = "ami-0123456789abcdef0"
}
`
	configAttrs := parserConfigAttributesForTest(t, "testdata/drift_encoding_redaction_marker.recorded.json", hclBody, resourceName)
	if _, ok := configAttrs["ami"].(string); !ok {
		t.Fatalf("config attributes = %#v, want a real string \"ami\" leaf (HCL cannot express a redaction marker)", configAttrs)
	}

	stateAttrs := stateAttributesForTest(t, `{
		"instance_type": "t3.micro",
		"ami": {
			"marker": "redacted:hmac-sha256:`+repeat64Zero+`",
			"reason": "unknown_provider_schema",
			"source": "resources.*.attributes.ami"
		}
	}`)
	if _, present := stateAttrs["ami"]; present {
		t.Fatalf("state attributes = %#v, want no \"ami\" key: a redaction marker must not survive as a comparable leaf, "+
			"and classifyAttributeDrift only fires when both config AND state carry the key", stateAttrs)
	}
	if stateAttrs["instance_type"] != configAttrs["instance_type"] {
		t.Fatalf("instance_type diverged: config = %v, state = %q; redacting a sibling key must not disturb this leaf",
			configAttrs["instance_type"], stateAttrs["instance_type"])
	}
}

const repeat64Zero = "0000000000000000000000000000000000000000000000000000000000000000"
