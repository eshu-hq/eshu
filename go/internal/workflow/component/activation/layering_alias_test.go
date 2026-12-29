// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func TestActivationAliasesComponentPackage(t *testing.T) {
	t.Parallel()

	if ConfigSchema != component.ActivationConfigSchema {
		t.Fatalf("ConfigSchema = %q, want %q", ConfigSchema, component.ActivationConfigSchema)
	}
	if reflect.TypeOf(Config{}) != reflect.TypeOf(component.ActivationConfig{}) {
		t.Fatal("Config must alias component.ActivationConfig")
	}
	if IsConfiguration("") != component.IsActivationConfiguration("") {
		t.Fatal("IsConfiguration diverged from component.IsActivationConfiguration")
	}
}
