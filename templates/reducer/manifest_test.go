// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
)

// templateID is the placeholder identity this template ships with. It is a
// literal, not ProducerID: adopters rename that constant too, and comparing
// against it would disarm the placeholder-digest tripwire.
const templateID = "dev.eshu.template.reducer"

var zeroDigest = "@sha256:" + strings.Repeat("0", 64)

// checkPinned rejects the all-zero digest once the manifest is renamed. The
// SDK's conformance harness already rejects tags and malformed digests; the
// zero digest matches that format but names no pullable image. The pristine
// template ships with it, so it is tolerated only while the manifest still
// carries the template identity. Renaming is the first adopter step; from
// then on this stays red until scripts/pin-digest.sh records the real digest.
func checkPinned(m conformance.Manifest) error {
	for _, artifact := range m.Spec.Artifacts {
		if strings.HasSuffix(artifact.Image, zeroDigest) && m.Metadata.ID != templateID {
			return fmt.Errorf("artifact image %q is the unpinned placeholder digest: run scripts/pin-digest.sh", artifact.Image)
		}
	}
	return nil
}

// TestManifestIsReleasable proves the committed manifest names this plugin
// and carries no placeholder digest once the template is renamed.
func TestManifestIsReleasable(t *testing.T) {
	t.Parallel()
	m := loadManifest(t)
	if m.Metadata.ID != ProducerID {
		t.Fatalf("manifest id = %q, want ProducerID %q", m.Metadata.ID, ProducerID)
	}
	if err := checkPinned(m); err != nil {
		t.Fatal(err)
	}
}

// TestRenamedManifestRejectsPlaceholderDigest is the control: a renamed
// plugin that still ships the zero digest fails, and a real digest passes.
func TestRenamedManifestRejectsPlaceholderDigest(t *testing.T) {
	t.Parallel()
	renamed := func(image string) conformance.Manifest {
		m := loadManifest(t)
		m.Metadata.ID = "dev.example.renamed"
		m.Spec.Artifacts = []conformance.Artifact{{Platform: "linux/amd64", Image: image}}
		return m
	}
	if err := checkPinned(renamed("ghcr.io/example/reducer" + zeroDigest)); err == nil {
		t.Fatal("renamed manifest with the zero digest passed")
	}
	if err := checkPinned(renamed("ghcr.io/example/reducer@sha256:" + strings.Repeat("ab", 32))); err != nil {
		t.Fatalf("renamed manifest with a real digest failed: %v", err)
	}
}
