// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"testing"

	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

func TestLoadSupplyChainImpactWinnersShards(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", 1, false},
		{"1", 1, false},
		{" 16 ", supplywinners.SupplyChainImpactWinnersShardCount, false},
		{"0", 0, true},
		{"2", 0, true},
		{"8", 0, true},
		{"32", 0, true},
		{"abc", 0, true},
	} {
		got, err := LoadSupplyChainImpactWinnersShards(func(k string) string {
			if k == supplyChainImpactWinnersShardsEnv {
				return tc.raw
			}
			return ""
		})
		if (err != nil) != tc.wantErr {
			t.Errorf("LoadSupplyChainImpactWinnersShards(%q) err = %v, wantErr %v", tc.raw, err, tc.wantErr)
		}
		if got != tc.want {
			t.Errorf("LoadSupplyChainImpactWinnersShards(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}
