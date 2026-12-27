// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"reflect"
	"testing"
)

func TestBuildRequestConfigSCIPArtifactPathsAndTriStateGoTypesEnabled(t *testing.T) {
	t.Parallel()

	base := sampleRequest()
	cfgDefault := buildRequestConfig(context.Background(), base)
	if _, ok := cfgDefault["scip_artifact_paths"]; ok {
		t.Fatalf("expected scip_artifact_paths omitted when empty, got %#v", cfgDefault["scip_artifact_paths"])
	}
	if _, ok := cfgDefault["go_types_enabled"]; ok {
		t.Fatalf("expected go_types_enabled omitted when nil, got %#v", cfgDefault["go_types_enabled"])
	}

	disabled := false
	reqDisabled := base
	reqDisabled.SCIPArtifactPaths = []string{"/ci/index.scip", "/ci/extra.scip"}
	reqDisabled.GoTypesEnabled = &disabled
	cfgDisabled := buildRequestConfig(context.Background(), reqDisabled)
	if got, ok := cfgDisabled["scip_artifact_paths"].([]string); !ok || !reflect.DeepEqual(got, []string{"/ci/index.scip", "/ci/extra.scip"}) {
		t.Fatalf("scip_artifact_paths = %#v, want []string{/ci/index.scip, /ci/extra.scip}", cfgDisabled["scip_artifact_paths"])
	}
	if got, ok := cfgDisabled["go_types_enabled"].(bool); !ok || got {
		t.Fatalf("go_types_enabled = %#v, want false", cfgDisabled["go_types_enabled"])
	}

	enabled := true
	reqEnabled := base
	reqEnabled.GoTypesEnabled = &enabled
	cfgEnabled := buildRequestConfig(context.Background(), reqEnabled)
	if got, ok := cfgEnabled["go_types_enabled"].(bool); !ok || !got {
		t.Fatalf("go_types_enabled = %#v, want true", cfgEnabled["go_types_enabled"])
	}
}
