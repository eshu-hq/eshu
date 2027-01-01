// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func TestProducerPrefix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		id      string
		want    string
		wantErr bool
	}{
		{id: "dev.acme.widgets", want: "dev_acme_widgets_"},
		{id: "acme-widgets", want: "acme_widgets_"},
		{id: "Acme", wantErr: true},
		{id: "9lives", wantErr: true},
		{id: "", wantErr: true},
		{id: "_x", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ProducerPrefix(tt.id)
		if (err != nil) != tt.wantErr {
			t.Fatalf("ProducerPrefix(%q) err = %v, wantErr %v", tt.id, err, tt.wantErr)
		}
		if got != tt.want {
			t.Fatalf("ProducerPrefix(%q) = %q, want %q", tt.id, got, tt.want)
		}
	}
}

func TestClassifySurface(t *testing.T) {
	t.Parallel()
	const producer = "dev.acme.widgets"
	tests := []struct {
		name    string
		surface component.ReducerSurface
		value   string
		want    SurfaceClass
	}{
		{"registered label is core", component.ReducerSurfaceLabel, "Workload", SurfaceCore},
		{"registered edge is core", component.ReducerSurfaceEdgeType, "DEPENDS_ON", SurfaceCore},
		{"undotted finding kind is core", component.ReducerSurfaceFindingKind, "exposed_secret", SurfaceCore},
		{"prefixed label is namespaced", component.ReducerSurfaceLabel, "dev_acme_widgets_Widget", SurfaceNamespaced},
		{"prefixed edge is namespaced", component.ReducerSurfaceEdgeType, "dev_acme_widgets_OWNS", SurfaceNamespaced},
		{"producer-dotted finding kind is namespaced", component.ReducerSurfaceFindingKind, "dev.acme.widgets.stale", SurfaceNamespaced},
		{"unregistered unprefixed label is denied", component.ReducerSurfaceLabel, "Service", SurfaceDenied},
		{"unregistered unprefixed edge is denied", component.ReducerSurfaceEdgeType, "OWNS", SurfaceDenied},
		{"bare prefix with no suffix is denied", component.ReducerSurfaceLabel, "dev_acme_widgets_", SurfaceDenied},
		{"another producer's prefix is denied", component.ReducerSurfaceLabel, "dev_other_widgets_Widget", SurfaceDenied},
		{"another producer's dotted kind is denied", component.ReducerSurfaceFindingKind, "dev.other.widgets.stale", SurfaceDenied},
		{"producer dot with no rest is denied", component.ReducerSurfaceFindingKind, "dev.acme.widgets.", SurfaceDenied},
		{"unknown surface is denied", component.ReducerSurface("nope"), "Workload", SurfaceDenied},
	}
	for _, tt := range tests {
		if got := ClassifySurface(producer, tt.surface, tt.value); got != tt.want {
			t.Errorf("%s: ClassifySurface(%q) = %q, want %q", tt.name, tt.value, got, tt.want)
		}
	}
}

func TestClassifySurfaceInvalidProducerNeverNamespaces(t *testing.T) {
	t.Parallel()
	if got := ClassifySurface("9bad", component.ReducerSurfaceLabel, "x_Widget"); got != SurfaceDenied {
		t.Fatalf("got %q, want denied", got)
	}
	if got := ClassifySurface("9bad", component.ReducerSurfaceLabel, "Workload"); got != SurfaceCore {
		t.Fatalf("registered label still classifies core, got %q", got)
	}
}
