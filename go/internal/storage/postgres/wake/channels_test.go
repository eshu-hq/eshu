// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestChannelsAlwaysStrictlyUnder63Bytes(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"",
		"code_call_materialization",
		"s3_external_principal_grant_materialization",
		"security_group_reachability_materialization",
		"ec2_block_device_kms_posture_materialization",
		"a_very_long_future_reducer_domain_name_exceeding_postgresql_namedatalen_limit_alpha",
		"a_very_long_future_reducer_domain_name_exceeding_postgresql_namedatalen_limit_beta",
		"Upper-Case.With/Punctuation!",
	}
	seenLong := map[string]string{}
	for _, in := range inputs {
		ch := ReducerLaneChannel(in)
		if err := ValidateChannel(ch); err != nil {
			t.Fatalf("ReducerLaneChannel(%q) = %q invalid: %v", in, ch, err)
		}
		if len(ch) >= 63 {
			t.Fatalf("ReducerLaneChannel(%q) = %q has len %d, want < 63", in, ch, len(ch))
		}
		if strings.HasPrefix(in, "a_very_long_") {
			if prev, dup := seenLong[ch]; dup {
				t.Fatalf("long domains %q and %q collided on channel %q", prev, in, ch)
			}
			seenLong[ch] = in
		}
	}

	for _, fixed := range []string{ChannelProjector, ChannelReducerAll, ChannelReducerAny} {
		if err := ValidateChannel(fixed); err != nil {
			t.Fatalf("fixed channel %q invalid: %v", fixed, err)
		}
	}
}

func TestReducerListenAndNotifyChannelRouting(t *testing.T) {
	t.Parallel()

	if got, want := ReducerListenChannels(nil), []string{ChannelReducerAll}; !slices.Equal(got, want) {
		t.Fatalf("unfiltered listen channels = %v, want %v", got, want)
	}
	filtered := ReducerListenChannels([]string{"supply_chain_impact", "code_call_materialization", "supply_chain_impact"})
	wantFiltered := []string{
		ReducerLaneChannel("code_call_materialization"),
		ReducerLaneChannel("supply_chain_impact"),
		ChannelReducerAny,
	}
	slices.Sort(wantFiltered)
	if !slices.Equal(filtered, wantFiltered) {
		t.Fatalf("filtered listen channels = %v, want %v", filtered, wantFiltered)
	}

	gotAll := ReducerNotifyChannels()
	wantAll := []string{ChannelReducerAll, ChannelReducerAny}
	if !slices.Equal(gotAll, wantAll) {
		t.Fatalf("domain-agnostic notify channels = %v, want %v", gotAll, wantAll)
	}

	gotDomain := ReducerNotifyChannels("supply_chain_impact", "supply_chain_impact")
	wantDomain := []string{ReducerLaneChannel("supply_chain_impact"), ChannelReducerAll}
	slices.Sort(wantDomain)
	if !slices.Equal(gotDomain, wantDomain) {
		t.Fatalf("domain-specific notify channels = %v, want %v", gotDomain, wantDomain)
	}
}

func TestLoadFallbackPollIntervalBounds(t *testing.T) {
	t.Parallel()

	d, err := LoadFallbackPollInterval(func(string) string { return "" })
	if err != nil || d != DefaultFallbackPollInterval {
		t.Fatalf("default fallback = (%s, %v), want (%s, nil)", d, err, DefaultFallbackPollInterval)
	}
	d, err = LoadFallbackPollInterval(func(string) string { return "4s" })
	if err != nil || d != 4*time.Second {
		t.Fatalf("4s fallback = (%s, %v), want (4s, nil)", d, err)
	}
	for _, bad := range []string{"500ms", "10s", "bogus"} {
		if _, err := LoadFallbackPollInterval(func(string) string { return bad }); err == nil {
			t.Fatalf("LoadFallbackPollInterval(%q) succeeded, want error", bad)
		}
	}
}
