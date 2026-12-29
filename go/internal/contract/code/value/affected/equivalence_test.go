// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package affected

import (
	"testing"
)

var _ = ShouldEmitRefresh

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		RefreshAffectedReposSignal,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestShouldEmitRefresh(t *testing.T) {
	tests := []struct {
		name    string
		writes  int
		signals map[string]float64
		want    bool
	}{
		{name: "no writes", writes: 0, signals: nil, want: false},
		{name: "absent signal fails open", writes: 3, signals: nil, want: true},
		{name: "explicit zero suppresses", writes: 3, signals: map[string]float64{RefreshAffectedReposSignal: 0}, want: false},
		{name: "positive signal emits", writes: 3, signals: map[string]float64{RefreshAffectedReposSignal: 2}, want: true},
	}
	for _, tt := range tests {
		if got := ShouldEmitRefresh(tt.writes, tt.signals); got != tt.want {
			t.Errorf("%s: ShouldEmitRefresh(%d, %v) = %v, want %v", tt.name, tt.writes, tt.signals, got, tt.want)
		}
	}
}
