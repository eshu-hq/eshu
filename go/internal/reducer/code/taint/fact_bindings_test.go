// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package taint

import (
	"slices"
	"testing"

	factscode "github.com/eshu-hq/eshu/go/internal/facts/code"
	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

var (
	_ *EvidenceHandler
	_ *InterprocEvidenceHandler
)

func TestCodeDataflowBindings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  contract.Binding
		want contract.Binding
	}{
		{
			name: "taint_evidence",
			got:  CodeDataflowEvidenceBinding,
			want: contract.Binding{
				ID:         "taint/evidence_handler_code_dataflow",
				FamilyID:   "code_dataflow",
				ReducerDir: "go/internal/reducer/code/taint",
				Symbol:     "EvidenceHandler",
				Kinds:      []string{factscode.TaintEvidenceFactKind},
			},
		},
		{
			name: "interproc_evidence",
			got:  CodeDataflowInterprocEvidenceBinding,
			want: contract.Binding{
				ID:         "taint/interproc_evidence_handler_code_dataflow",
				FamilyID:   "code_dataflow",
				ReducerDir: "go/internal/reducer/code/taint",
				Symbol:     "InterprocEvidenceHandler",
				Kinds:      []string{factscode.InterprocEvidenceFactKind},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if tc.got.ID != tc.want.ID {
				t.Errorf("ID = %q, want %q", tc.got.ID, tc.want.ID)
			}
			if tc.got.FamilyID != tc.want.FamilyID {
				t.Errorf("FamilyID = %q, want %q", tc.got.FamilyID, tc.want.FamilyID)
			}
			if tc.got.ReducerDir != tc.want.ReducerDir {
				t.Errorf("ReducerDir = %q, want %q", tc.got.ReducerDir, tc.want.ReducerDir)
			}
			if tc.got.Symbol != tc.want.Symbol {
				t.Errorf("Symbol = %q, want %q", tc.got.Symbol, tc.want.Symbol)
			}
			if !slices.Equal(tc.got.Kinds, tc.want.Kinds) {
				t.Errorf("Kinds = %v, want %v", tc.got.Kinds, tc.want.Kinds)
			}
		})
	}
}
