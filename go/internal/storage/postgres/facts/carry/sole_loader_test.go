// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type recordingQueryer struct {
	query string
	args  []any
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.query, q.args = query, args
	return &fakeRows{}, nil
}

func TestReadCarrySourceQueryPinsSoleLoaderAndFixedServiceSQL(t *testing.T) {
	t.Parallel()
	for _, fragment := range []string{
		"unnest($3::text[], $4::text[], $9::text[]) AS selector(fact_kind, service_key, fixed_service)",
		"unnest($5::text[], $6::text[], $10::text[]) WITH ORDINALITY AS slice(service, region, sole_loader, ordinal)",
		"selector.fixed_service <> ''",
		"slice.sole_loader = 'true'",
		"selector.fixed_service = slice.service",
		"selector.service_key <> ''",
		"slice.sole_loader = 'true' OR fact.payload ->> 'region' IN (slice.region, $7)",
		"fact.fact_kind = ANY($11::text[])",
	} {
		if !strings.Contains(readCarrySourceQuery, fragment) {
			t.Errorf("readCarrySourceQuery missing %q", fragment)
		}
	}
}

func TestReadCarrySourceSoleLoaderQueryArgs(t *testing.T) {
	t.Parallel()

	t.Run("securityhub sole-loader drops inactive TA selectors and passes sole_loader=true", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{}
		store, err := NewStore(q)
		if err != nil {
			t.Fatalf("NewStore() error = %v", err)
		}
		_, err = store.ReadCarrySource(context.Background(), awscarry.SourceQuery{
			ScopeID: "scope", GenerationID: "gen-2",
			Selectors:    awscarry.Selectors(),
			Slices:       []awscarry.Slice{{ServiceKind: "securityhub", Region: "us-east-1", SoleLoader: true}},
			GlobalRegion: awscarry.GlobalRegion,
		})
		if err != nil {
			t.Fatalf("ReadCarrySource() error = %v", err)
		}
		if len(q.args) != 11 {
			t.Fatalf("arg count = %d, want 11", len(q.args))
		}
		kinds := []string(q.args[2].(array.StringArray))
		for _, taKind := range []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind} {
			if slices.Contains(kinds, taKind) {
				t.Errorf("kinds ($3) unexpectedly includes inactive TA kind %q", taKind)
			}
		}
		if got := []string(q.args[9].(array.StringArray)); !slices.Equal(got, []string{"true"}) {
			t.Fatalf("soleLoaders ($10) = %v, want [true]", got)
		}
		fixedVal, err := q.args[10].(array.StringArray).Value()
		if err != nil || fixedVal != "{}" {
			t.Fatalf("fixedKinds ($11) Value() = (%v, %v), want ({}, nil)", fixedVal, err)
		}
	})

	t.Run("trustedadvisor non-sole-loader omits TA kinds and passes sole_loader=false", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{}
		store, _ := NewStore(q)
		_, err := store.ReadCarrySource(context.Background(), awscarry.SourceQuery{
			ScopeID: "scope", GenerationID: "gen-2",
			Selectors:    awscarry.Selectors(),
			Slices:       []awscarry.Slice{{ServiceKind: awscarry.ServiceTrustedAdvisor, Region: "us-east-1", SoleLoader: false}},
			GlobalRegion: awscarry.GlobalRegion,
		})
		if err != nil {
			t.Fatalf("ReadCarrySource() error = %v", err)
		}
		kinds := []string(q.args[2].(array.StringArray))
		for _, taKind := range []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind} {
			if slices.Contains(kinds, taKind) {
				t.Errorf("non-sole-loader TA kinds ($3) unexpectedly includes %q", taKind)
			}
		}
		if got := []string(q.args[9].(array.StringArray)); !slices.Equal(got, []string{"false"}) {
			t.Fatalf("soleLoaders ($10) = %v, want [false]", got)
		}
		fixedVal, err := q.args[10].(array.StringArray).Value()
		if err != nil || fixedVal != "{}" {
			t.Fatalf("fixedKinds ($11) Value() = (%v, %v), want ({}, nil)", fixedVal, err)
		}
	})

	t.Run("mixed sole-loader securityhub, multi-region guardduty, and sole-loader trustedadvisor", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{}
		store, _ := NewStore(q)
		_, err := store.ReadCarrySource(context.Background(), awscarry.SourceQuery{
			ScopeID: "scope", GenerationID: "gen-2",
			Selectors: awscarry.Selectors(),
			Slices: []awscarry.Slice{
				{ServiceKind: "guardduty", Region: "us-east-1", SoleLoader: false},
				{ServiceKind: "securityhub", Region: "us-east-1", SoleLoader: true},
				{ServiceKind: awscarry.ServiceTrustedAdvisor, Region: "us-east-1", SoleLoader: true},
			},
			GlobalRegion: awscarry.GlobalRegion,
		})
		if err != nil {
			t.Fatalf("ReadCarrySource() error = %v", err)
		}
		if got := []string(q.args[9].(array.StringArray)); !slices.Equal(got, []string{"false", "true", "true"}) {
			t.Fatalf("soleLoaders ($10) = %v, want [false true true]", got)
		}
		distinctKeys := []string(q.args[7].(array.StringArray))
		if slices.Contains(distinctKeys, "") {
			t.Fatalf("distinctKeys ($8) contains empty string: %v", distinctKeys)
		}
		wantFixed := []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind}
		slices.Sort(wantFixed)
		if got := []string(q.args[10].(array.StringArray)); !slices.Equal(got, wantFixed) {
			t.Fatalf("fixedKinds ($11) = %v, want %v", got, wantFixed)
		}
		kinds := []string(q.args[2].(array.StringArray))
		fixedServices := []string(q.args[8].(array.StringArray))
		for _, taKind := range wantFixed {
			idx := slices.Index(kinds, taKind)
			if idx < 0 {
				t.Fatalf("kinds ($3) missing %q", taKind)
			}
			if fixedServices[idx] != awscarry.ServiceTrustedAdvisor {
				t.Errorf("fixedServices[%d] for %q = %q, want %q", idx, taKind, fixedServices[idx], awscarry.ServiceTrustedAdvisor)
			}
		}
	})

	t.Run("TA-only selectors with non-sole-loader slice keep non-nil empty arrays", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{}
		store, _ := NewStore(q)
		_, err := store.ReadCarrySource(context.Background(), awscarry.SourceQuery{
			ScopeID: "scope", GenerationID: "gen-2",
			Selectors: []awscarry.KindSelector{
				{FactKind: cloud.TrustedAdvisorCheckFactKind, FixedService: awscarry.ServiceTrustedAdvisor},
			},
			Slices:       []awscarry.Slice{{ServiceKind: awscarry.ServiceTrustedAdvisor, Region: "us-east-1", SoleLoader: false}},
			GlobalRegion: awscarry.GlobalRegion,
		})
		if err != nil {
			t.Fatalf("ReadCarrySource() error = %v", err)
		}
		for idx, name := range map[int]string{7: "distinctKeys", 10: "fixedKinds"} {
			val, err := q.args[idx].(array.StringArray).Value()
			if err != nil || val != "{}" {
				t.Fatalf("%s Value() = (%v, %v), want ({}, nil)", name, val, err)
			}
		}
	})
}

func TestVerifySourceWriterRecordsSoleLoaderFlag(t *testing.T) {
	t.Parallel()
	store, _ := NewStore(&noQueryer{})
	exec := &recordingExec{affected: 1}
	v := awscarry.Verification{
		ScopeID: "scope", GenerationID: "gen-new", SourceGenerationID: "gen-old",
		Markers: []awscarry.Marker{
			{
				ServiceKind: "guardduty", Region: "us-east-1", ErrorClass: "throttled",
				SourceGenerationID: "gen-old", CarriedFacts: 1,
				OldestObservedAt: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
			},
			{
				ServiceKind: "securityhub", Region: "us-east-1", ErrorClass: "throttled",
				SourceGenerationID: "gen-old", CarriedFacts: 3,
				OldestObservedAt: time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC),
				SoleLoader:       true,
			},
		},
	}
	if err := store.VerifySourceWriter(v)(context.Background(), exec); err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	var markers []map[string]any
	if err := json.Unmarshal([]byte(exec.args[3].(string)), &markers); err != nil || len(markers) != 2 {
		t.Fatalf("marker arg = %v (err %v)", exec.args[3], err)
	}
	if _, ok := markers[0]["sole_loader"]; ok {
		t.Fatalf("non-sole-loader marker unexpectedly set sole_loader: %v", markers[0])
	}
	if markers[1]["sole_loader"] != true {
		t.Fatalf("sole-loader marker = %v, want sole_loader=true", markers[1])
	}
}
