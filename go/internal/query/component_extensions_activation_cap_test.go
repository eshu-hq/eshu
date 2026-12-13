// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/component"
)

func TestSanitizedComponentExtensionsCapsActivations(t *testing.T) {
	t.Parallel()

	entry := component.RegistryReadbackComponent{
		InstalledComponent: component.InstalledComponent{ID: "dev.eshu.collector.aws", Version: "1.0.0"},
	}
	for i := 0; i < componentExtensionActivationLimit+7; i++ {
		entry.Activations = append(entry.Activations, component.Activation{
			InstanceID: fmt.Sprintf("instance-%04d", i),
			Mode:       "manual",
		})
	}

	rows := sanitizedComponentExtensions([]component.RegistryReadbackComponent{entry})
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	row := rows[0]
	if got, want := len(row.Activations), componentExtensionActivationLimit; got != want {
		t.Fatalf("len(activations) = %d, want %d", got, want)
	}
	if !row.ActivationsTruncated {
		t.Fatal("activations_truncated = false, want true")
	}
	if got, want := row.Activations[0].InstanceID, "instance-0000"; got != want {
		t.Fatalf("first activation = %q, want %q (registry order kept)", got, want)
	}
	if got, want := row.Activations[len(row.Activations)-1].InstanceID, fmt.Sprintf("instance-%04d", componentExtensionActivationLimit-1); got != want {
		t.Fatalf("last kept activation = %q, want %q", got, want)
	}
}

func TestSanitizedComponentExtensionsBelowActivationCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	entry := component.RegistryReadbackComponent{
		InstalledComponent: component.InstalledComponent{
			ID:          "dev.eshu.collector.aws",
			Activations: []component.Activation{{InstanceID: "a", Mode: "manual"}},
		},
	}
	row := sanitizedComponentExtensions([]component.RegistryReadbackComponent{entry})[0]
	if len(row.Activations) != 1 || row.ActivationsTruncated {
		t.Fatalf("activations = %d truncated = %v, want 1/false", len(row.Activations), row.ActivationsTruncated)
	}
}
