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
		"unnest($3::text[], $4::text[]) AS selector(fact_kind, service_key)",
		"unnest($5::text[], $6::text[], $9::text[]) WITH ORDINALITY AS slice(service, region, sole_loader, ordinal)",
		"ON slice.service = fact.payload ->> selector.service_key",
		"slice.sole_loader = 'true' OR fact.payload ->> 'region' IN (slice.region, $7)",
		"AND EXISTS (",
	} {
		if !strings.Contains(readCarrySourceQuery, fragment) {
			t.Errorf("readCarrySourceQuery missing %q", fragment)
		}
	}
	for _, fragment := range []string{
		"selectors AS NOT MATERIALIZED (",
		"unnest($3::text[], $4::text[]) AS selector(fact_kind, service_key)",
		"fixed_selectors AS NOT MATERIALIZED (",
		"unnest($10::text[], $11::text[]) AS selector(fact_kind, fixed_service)",
		"slices AS NOT MATERIALIZED (",
		"unnest($5::text[], $6::text[], $9::text[]) WITH ORDINALITY AS slice(service, region, sole_loader, ordinal)",
		"SELECT DISTINCT ON (candidate.fact_id)",
		"ON slice.service = fact.payload ->> selector.service_key",
		"AND EXISTS (",
		"UNION ALL",
		"FROM fixed_selectors AS selector",
		"ON slice.service = selector.fixed_service",
		"AND slice.sole_loader = 'true'",
		"AND fact.fact_kind = selector.fact_kind",
	} {
		if !strings.Contains(readCarrySourceFixedServiceQuery, fragment) {
			t.Errorf("readCarrySourceFixedServiceQuery missing %q", fragment)
		}
	}
	for _, forbidden := range []string{
		"CASE",
		"service_key.field = ''",
	} {
		if strings.Contains(readCarrySourceFixedServiceQuery, forbidden) {
			t.Errorf("readCarrySourceFixedServiceQuery unexpectedly contains %q", forbidden)
		}
	}
}

func TestReadCarrySourceSoleLoaderQueryArgs(t *testing.T) {
	t.Parallel()

	t.Run("securityhub sole-loader drops inactive TA selectors and uses standard equality query", func(t *testing.T) {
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
		if q.query != readCarrySourceQuery {
			t.Fatal("expected readCarrySourceQuery when no fixed-service slice is active")
		}
		if len(q.args) != 9 {
			t.Fatalf("arg count = %d, want 9", len(q.args))
		}
		kinds := []string(q.args[2].(array.StringArray))
		for _, taKind := range []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind} {
			if slices.Contains(kinds, taKind) {
				t.Errorf("kinds ($3) unexpectedly includes inactive TA kind %q", taKind)
			}
		}
		if got := []string(q.args[8].(array.StringArray)); !slices.Equal(got, []string{"true"}) {
			t.Fatalf("soleLoaders ($9) = %v, want [true]", got)
		}
		distinctKeys := []string(q.args[7].(array.StringArray))
		if slices.Contains(distinctKeys, "") {
			t.Fatalf("distinctKeys ($8) unexpectedly contains empty sentinel: %v", distinctKeys)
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
		if q.query != readCarrySourceQuery {
			t.Fatal("expected readCarrySourceQuery for non-sole-loader TA slice")
		}
		if len(q.args) != 9 {
			t.Fatalf("arg count = %d, want 9", len(q.args))
		}
		kinds := []string(q.args[2].(array.StringArray))
		for _, taKind := range []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind} {
			if slices.Contains(kinds, taKind) {
				t.Errorf("non-sole-loader TA kinds ($3) unexpectedly includes %q", taKind)
			}
		}
		if got := []string(q.args[8].(array.StringArray)); !slices.Equal(got, []string{"false"}) {
			t.Fatalf("soleLoaders ($9) = %v, want [false]", got)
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
		if q.query != readCarrySourceFixedServiceQuery {
			t.Fatal("expected readCarrySourceFixedServiceQuery when sole-loader TA slice is active")
		}
		if len(q.args) != 11 {
			t.Fatalf("arg count = %d, want 11", len(q.args))
		}
		if got := []string(q.args[8].(array.StringArray)); !slices.Equal(got, []string{"false", "true", "true"}) {
			t.Fatalf("soleLoaders ($9) = %v, want [false true true]", got)
		}
		distinctKeys := []string(q.args[7].(array.StringArray))
		if slices.Contains(distinctKeys, "") {
			t.Fatalf("distinctKeys ($8) unexpectedly contains empty sentinel: %v", distinctKeys)
		}
		standardKinds := []string(q.args[2].(array.StringArray))
		wantFixed := []string{cloud.TrustedAdvisorCheckFactKind, cloud.TrustedAdvisorResourceFactKind}
		for _, taKind := range wantFixed {
			if slices.Contains(standardKinds, taKind) {
				t.Errorf("standardKinds ($3) unexpectedly includes fixed-service kind %q", taKind)
			}
		}
		if got := []string(q.args[9].(array.StringArray)); !slices.Equal(got, wantFixed) {
			t.Fatalf("fixedKinds ($10) = %v, want %v", got, wantFixed)
		}
		wantServices := []string{awscarry.ServiceTrustedAdvisor, awscarry.ServiceTrustedAdvisor}
		if got := []string(q.args[10].(array.StringArray)); !slices.Equal(got, wantServices) {
			t.Fatalf("fixedServices ($11) = %v, want %v", got, wantServices)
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
		if q.query != readCarrySourceQuery {
			t.Fatal("expected readCarrySourceQuery when no fixed-service slice is sole-loader")
		}
		for _, idx := range []int{2, 3, 7} {
			val, err := q.args[idx].(array.StringArray).Value()
			if err != nil || val != "{}" {
				t.Fatalf("arg[%d] Value() = (%v, %v), want ({}, nil)", idx, val, err)
			}
		}
	})

	t.Run("TA-only selectors with sole-loader slice keep standard arm empty and populate fixed arm", func(t *testing.T) {
		t.Parallel()
		q := &recordingQueryer{}
		store, _ := NewStore(q)
		_, err := store.ReadCarrySource(context.Background(), awscarry.SourceQuery{
			ScopeID: "scope", GenerationID: "gen-2",
			Selectors: []awscarry.KindSelector{
				{FactKind: cloud.TrustedAdvisorCheckFactKind, FixedService: awscarry.ServiceTrustedAdvisor},
			},
			Slices:       []awscarry.Slice{{ServiceKind: awscarry.ServiceTrustedAdvisor, Region: "us-east-1", SoleLoader: true}},
			GlobalRegion: awscarry.GlobalRegion,
		})
		if err != nil {
			t.Fatalf("ReadCarrySource() error = %v", err)
		}
		if q.query != readCarrySourceFixedServiceQuery {
			t.Fatal("expected readCarrySourceFixedServiceQuery for sole-loader TA-only query")
		}
		if len(q.args) != 11 {
			t.Fatalf("arg count = %d, want 11", len(q.args))
		}
		for _, idx := range []int{2, 3, 7} {
			val, err := q.args[idx].(array.StringArray).Value()
			if err != nil || val != "{}" {
				t.Fatalf("arg[%d] Value() = (%v, %v), want ({}, nil)", idx, val, err)
			}
		}
		if got := []string(q.args[9].(array.StringArray)); !slices.Equal(got, []string{cloud.TrustedAdvisorCheckFactKind}) {
			t.Fatalf("fixedKinds ($10) = %v, want [%s]", got, cloud.TrustedAdvisorCheckFactKind)
		}
		if got := []string(q.args[10].(array.StringArray)); !slices.Equal(got, []string{awscarry.ServiceTrustedAdvisor}) {
			t.Fatalf("fixedServices ($11) = %v, want [%s]", got, awscarry.ServiceTrustedAdvisor)
		}
	})
}

func TestSplitCarrySelectorsOmitsEmptyKeySelector(t *testing.T) {
	t.Parallel()
	selectors := []awscarry.KindSelector{
		{FactKind: "empty_key"},
		{FactKind: cloud.AWSResourceFactKind, ServiceKeyField: "service_kind"},
		{FactKind: cloud.TrustedAdvisorCheckFactKind, FixedService: awscarry.ServiceTrustedAdvisor},
	}
	carrySlices := []awscarry.Slice{
		{ServiceKind: "guardduty", Region: "us-east-1"},
		{ServiceKind: awscarry.ServiceTrustedAdvisor, Region: "us-east-1", SoleLoader: true},
	}
	standardKinds, standardKeys, fixedKinds, fixedServices := splitCarrySelectors(selectors, carrySlices)
	if !slices.Equal(standardKinds, []string{cloud.AWSResourceFactKind}) {
		t.Fatalf("standardKinds = %v, want [%s]", standardKinds, cloud.AWSResourceFactKind)
	}
	if !slices.Equal(standardKeys, []string{"service_kind"}) {
		t.Fatalf("standardKeys = %v, want [service_kind]", standardKeys)
	}
	if !slices.Equal(fixedKinds, []string{cloud.TrustedAdvisorCheckFactKind}) {
		t.Fatalf("fixedKinds = %v, want [%s]", fixedKinds, cloud.TrustedAdvisorCheckFactKind)
	}
	if !slices.Equal(fixedServices, []string{awscarry.ServiceTrustedAdvisor}) {
		t.Fatalf("fixedServices = %v, want [%s]", fixedServices, awscarry.ServiceTrustedAdvisor)
	}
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
