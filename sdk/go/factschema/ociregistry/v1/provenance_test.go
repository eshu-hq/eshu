// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestImageManifestProvenanceWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"repository_id":"r","digest":"d","annotations":{"org.opencontainers.image.vendor":"eshu"},
		"subject":{},"os":"linux","architecture":"arm64","variant":"v8",
		"created":"2026-01-02T03:04:05Z","licenses":"MIT","vendor":"eshu","base_image_name":"alpine:3",
		"base_image_digest":"sha256:base","source_repository":"https://example.test/repo","source_revision":"rev1"}`,
		ImageManifest{
			RepositoryID: "r", Digest: "d",
			Annotations: map[string]string{AnnotationVendor: "eshu"},
			Subject:     &Descriptor{},
			OS:          new("linux"), Architecture: new("arm64"), Variant: new("v8"),
			Created: new("2026-01-02T03:04:05Z"), Licenses: new("MIT"), Vendor: new("eshu"),
			BaseImageName: new("alpine:3"), BaseImageDigest: new("sha256:base"),
			SourceRepository: new("https://example.test/repo"), SourceRevision: new("rev1"),
		})
}

func TestImageIndexPlatformManifestsWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"repository_id":"r","digest":"d","annotations":{"org.opencontainers.image.revision":"rev1"},
		"subject":{},"created":"2026-01-02T03:04:05Z","licenses":"MIT","vendor":"eshu","base_image_name":"alpine:3",
		"base_image_digest":"sha256:base","source_repository":"https://example.test/repo","source_revision":"rev1",
		"platform_manifests":[{"digest":"sha256:child","media_type":"application/vnd.oci.image.manifest.v1+json",
			"os":"windows","architecture":"amd64","variant":"v2","os_version":"10.0","config_digest":"sha256:cfg",
			"created":"2026-01-02T03:04:05Z","base_image_name":"base","base_image_digest":"sha256:b",
			"source_repository":"src","source_revision":"r2"}]}`,
		ImageIndex{
			RepositoryID: "r", Digest: "d",
			Annotations: map[string]string{AnnotationRevision: "rev1"},
			Subject:     &Descriptor{},
			Created:     new("2026-01-02T03:04:05Z"), Licenses: new("MIT"), Vendor: new("eshu"),
			BaseImageName: new("alpine:3"), BaseImageDigest: new("sha256:base"),
			SourceRepository: new("https://example.test/repo"), SourceRevision: new("rev1"),
			PlatformManifests: []PlatformManifest{{
				Digest: new("sha256:child"), MediaType: new("application/vnd.oci.image.manifest.v1+json"),
				OS: new("windows"), Architecture: new("amd64"), Variant: new("v2"), OSVersion: new("10.0"),
				ConfigDigest: new("sha256:cfg"), Created: new("2026-01-02T03:04:05Z"),
				BaseImageName: new("base"), BaseImageDigest: new("sha256:b"),
				SourceRepository: new("src"), SourceRevision: new("r2"),
			}},
		})
}

func TestImageDescriptorPlatformWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"repository_id":"r","digest":"d","annotations":{"k":"v"},"subject":{},
		"os":"linux","architecture":"arm","variant":"v7"}`,
		ImageDescriptor{
			RepositoryID: "r", Digest: "d",
			Annotations: map[string]string{"k": "v"},
			Subject:     &Descriptor{},
			OS:          new("linux"), Architecture: new("arm"), Variant: new("v7"),
		})
}

func TestProvenanceAnnotationKeys(t *testing.T) {
	t.Parallel()

	want := []string{
		"org.opencontainers.image.created",
		"org.opencontainers.image.source",
		"org.opencontainers.image.revision",
		"org.opencontainers.image.licenses",
		"org.opencontainers.image.vendor",
		"org.opencontainers.image.base.name",
		"org.opencontainers.image.base.digest",
	}
	if !reflect.DeepEqual(ProvenanceAnnotationKeys, want) {
		t.Fatalf("ProvenanceAnnotationKeys = %v, want %v", ProvenanceAnnotationKeys, want)
	}
}

func TestProvenanceFieldsOmittedWhenUnset(t *testing.T) {
	t.Parallel()

	const identity = `{"repository_id":"r","digest":"d"}`
	assertEncodes(t, ImageManifest{RepositoryID: "r", Digest: "d"}, identity)
	assertEncodes(t, ImageIndex{RepositoryID: "r", Digest: "d"}, identity)
	assertEncodes(t, ImageDescriptor{RepositoryID: "r", Digest: "d"}, identity)
	assertEncodes(t, PlatformManifest{}, `{}`)
}

// assertWireShape decodes wire into T, requires every field to land on the
// struct field want names, and requires want to encode back to exactly wire.
func assertWireShape[T any](t *testing.T, wire string, want T) {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(wire), &got); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotWire, wantWire map[string]any
	if err := json.Unmarshal(encoded, &gotWire); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if err := json.Unmarshal([]byte(wire), &wantWire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(gotWire, wantWire) {
		t.Fatalf("encoded = %s, want %s", encoded, wire)
	}
}

// assertEncodes requires value to encode to exactly want, which pins the
// omitempty behavior of its optional fields.
func assertEncodes(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal = %s, want %s", got, want)
	}
}
