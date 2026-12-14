// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

type recordingAccountResourceStore struct {
	stubDNSStore
	loaded []providerAccountKey
	errFor map[providerAccountKey]error
}

func (s *recordingAccountResourceStore) LoadActiveAccountResources(ctx context.Context, provider, accountID string) ([]clouddns.AccountResourceFact, error) {
	key := providerAccountKey{provider: provider, accountID: accountID}
	s.loaded = append(s.loaded, key)
	if err, ok := s.errFor[key]; ok {
		return nil, err
	}
	return s.stubDNSStore.LoadActiveAccountResources(ctx, provider, accountID)
}

func TestBuildDNSJoinIndexGCPAliasesAndErrorWrap(t *testing.T) {
	t.Parallel()

	const (
		projectID     = "demo-proj"
		projectNumber = "123456789"
		bucketName    = "//storage.googleapis.com/projects/_/buckets/demo-bucket"
	)

	t.Run("non-GCP account does not enqueue GCP aliases", func(t *testing.T) {
		t.Parallel()
		store := &recordingAccountResourceStore{}
		handler := Handler{Store: store}
		zoneEnv := gcpResourceFact("f-zone", projectID, "dns.googleapis.com/ManagedZone", gcpPlaintextZone, map[string]any{
			"project_number": projectNumber,
		})

		_, err := handler.buildDNSJoinIndex(
			context.Background(),
			gcpPlaintextScope,
			[]facts.Envelope{zoneEnv},
			[]providerAccountKey{{provider: providerAWS, accountID: projectID}},
		)
		if err != nil {
			t.Fatalf("buildDNSJoinIndex() error = %v", err)
		}
		wantLoaded := []providerAccountKey{{provider: providerAWS, accountID: projectID}}
		if !reflect.DeepEqual(store.loaded, wantLoaded) {
			t.Fatalf("loaded accounts = %#v, want %#v", store.loaded, wantLoaded)
		}
	})

	t.Run("secondary GCP alias discovered from active account resources is loaded", func(t *testing.T) {
		t.Parallel()
		zonePayload, err := json.Marshal(map[string]any{
			"full_resource_name": gcpPlaintextZone,
			"asset_type":         "dns.googleapis.com/ManagedZone",
			"project_id":         projectID,
			"location":           "global",
			"attributes":         map[string]any{"project_number": projectNumber},
		})
		if err != nil {
			t.Fatalf("marshal zone payload: %v", err)
		}
		bucketPayload, err := json.Marshal(map[string]any{
			"full_resource_name": bucketName,
			"asset_type":         gcpAssetStorageBucket,
			"project_id":         "_",
			"location":           "global",
			"attributes":         map[string]any{"ancestors": []string{"projects/" + projectNumber}},
		})
		if err != nil {
			t.Fatalf("marshal bucket payload: %v", err)
		}
		store := &recordingAccountResourceStore{
			stubDNSStore: stubDNSStore{
				accountResources: map[string][]clouddns.AccountResourceFact{
					"gcp:" + projectID: {{
						ScopeID:      "scope:gcp-zones",
						GenerationID: "gen-zones-1",
						FactKind:     cloud.GCPCloudResourceFactKind,
						Payload:      zonePayload,
					}},
					"gcp:" + projectNumber: {{
						ScopeID:      "scope:gcp-buckets",
						GenerationID: "gen-buckets-1",
						FactKind:     cloud.GCPCloudResourceFactKind,
						Payload:      bucketPayload,
					}},
				},
			},
		}
		handler := Handler{Store: store}

		joinIdx, err := handler.buildDNSJoinIndex(
			context.Background(),
			gcpPlaintextScope,
			nil,
			[]providerAccountKey{{provider: providerGCP, accountID: projectID}},
		)
		if err != nil {
			t.Fatalf("buildDNSJoinIndex() error = %v", err)
		}
		wantLoaded := []providerAccountKey{
			{provider: providerGCP, accountID: projectID},
			{provider: providerGCP, accountID: projectNumber},
		}
		if !reflect.DeepEqual(store.loaded, wantLoaded) {
			t.Fatalf("loaded accounts = %#v, want %#v", store.loaded, wantLoaded)
		}
		wantUID := payloadcore.CloudResourceUID("_", "global", gcpAssetStorageBucket, bucketName)
		gotUID, ambig := joinIdx.resolveGCPTargetUID(joinIdx.gcpLookupProjectKeys(projectID, ""), "demo-bucket.", []string{gcpStorageCNAMEHost})
		if gotUID != wantUID || ambig {
			t.Fatalf("resolveGCPTargetUID() = (%q, %v), want (%q, false)", gotUID, ambig, wantUID)
		}
	})

	t.Run("wraps LoadActiveAccountResources error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("db timeout")
		store := &recordingAccountResourceStore{
			errFor: map[providerAccountKey]error{
				{provider: providerGCP, accountID: projectID}: sentinel,
			},
		}
		handler := Handler{Store: store}

		_, err := handler.buildDNSJoinIndex(
			context.Background(),
			gcpPlaintextScope,
			nil,
			[]providerAccountKey{{provider: providerGCP, accountID: projectID}},
		)
		if !errors.Is(err, sentinel) {
			t.Fatalf("buildDNSJoinIndex() error = %v, want errors.Is(_, %v)", err, sentinel)
		}
	})
}

func TestBuildGCPDNSItemValidationAndResolutionStats(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen}
	env := facts.Envelope{FactID: "f-rec", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen}
	proj := "demo-proj"
	recName := "app.example.com."

	t.Run("missing individual required fields return empty item", func(t *testing.T) {
		t.Parallel()
		idx := newResourceJoinIndex()
		cases := map[string]gcpv1.DNSRecord{
			"missing zone": {
				RecordNameFingerprint: "fp:1",
				RecordType:            "CNAME",
			},
			"missing record name fingerprint": {
				ManagedZoneFullResourceName: gcpPlaintextZone,
				RecordType:                  "CNAME",
			},
			"missing record type": {
				ManagedZoneFullResourceName: gcpPlaintextZone,
				RecordNameFingerprint:       "fp:1",
			},
		}
		for name, rec := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				got := buildGCPDNSItem(intent, env, rec, idx)
				if got.record.RecordUID != "" {
					t.Fatalf("RecordUID = %q, want empty item", got.record.RecordUID)
				}
			})
		}
	})

	t.Run("resolution stats and record type candidate filtering", func(t *testing.T) {
		t.Parallel()
		resolvedIdx := newResourceJoinIndex()
		resolvedIdx.indexEnvelope(gcpResourceFact("f-zone", proj, "dns.googleapis.com/ManagedZone", gcpPlaintextZone, nil))
		resolvedIdx.indexEnvelope(gcpResourceFact("f-app", proj, gcpAppEngineAsset, gcpAppEngineName, map[string]any{
			"default_hostname": "demo-proj.appspot.com",
		}))

		ambigIdx := newResourceJoinIndex()
		ambigIdx.indexEnvelope(gcpResourceFact("f-zone", proj, "dns.googleapis.com/ManagedZone", gcpPlaintextZone, nil))
		ambigIdx.indexEnvelope(gcpResourceFact("f-app-1", proj, gcpAppEngineAsset, gcpAppEngineName, map[string]any{
			"default_hostname": "demo-proj.appspot.com",
		}))
		ambigIdx.indexEnvelope(gcpResourceFact("f-app-2", proj, gcpAppEngineAsset, gcpAppEngineName+"-2", map[string]any{
			"default_hostname": "demo-proj.appspot.com",
		}))

		emptyIdx := newResourceJoinIndex()

		appUID := payloadcore.CloudResourceUID(proj, "global", gcpAppEngineAsset, gcpAppEngineName)
		cases := []struct {
			name               string
			idx                *resourceJoinIndex
			rec                gcpv1.DNSRecord
			wantZoneUnresolved bool
			wantTargetMissing  bool
			wantTargetAmbig    bool
			wantTargetUID      string
		}{
			{
				name: "resolved zone and resolved CNAME target",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:cname:hit",
					RecordName:                  &recName,
					RecordType:                  "CNAME",
					Targets:                     []string{"demo-proj.appspot.com."},
				},
				wantTargetUID: appUID,
			},
			{
				name: "unresolved zone and missing CNAME target",
				idx:  emptyIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:cname:miss",
					RecordName:                  &recName,
					RecordType:                  "CNAME",
					Targets:                     []string{"missing.appspot.com."},
				},
				wantZoneUnresolved: true,
				wantTargetMissing:  true,
			},
			{
				name: "resolved zone and ambiguous CNAME target",
				idx:  ambigIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:cname:ambig",
					RecordName:                  &recName,
					RecordType:                  "CNAME",
					Targets:                     []string{"demo-proj.appspot.com."},
				},
				wantTargetAmbig: true,
			},
			{
				name: "plaintext A record populates candidates and marks targetMissing",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:a:1",
					RecordName:                  &recName,
					RecordType:                  "A",
					Targets:                     []string{"203.0.113.10"},
				},
				wantTargetMissing: true,
			},
			{
				name: "plaintext AAAA record populates candidates and marks targetMissing",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:aaaa:1",
					RecordName:                  &recName,
					RecordType:                  "AAAA",
					Targets:                     []string{"2001:db8::1"},
				},
				wantTargetMissing: true,
			},
			{
				name: "plaintext TXT record leaves candidates empty",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:txt:1",
					RecordName:                  &recName,
					RecordType:                  "TXT",
					Targets:                     []string{"v=spf1 -all"},
				},
			},
			{
				name: "plaintext MX record leaves candidates empty",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:mx:1",
					RecordName:                  &recName,
					RecordType:                  "MX",
					Targets:                     []string{"10 mail.example.com."},
				},
			},
			{
				name: "fingerprinted CNAME leaves candidates empty",
				idx:  resolvedIdx,
				rec: gcpv1.DNSRecord{
					ManagedZoneFullResourceName: gcpPlaintextZone,
					ManagedZoneProjectID:        &proj,
					RecordNameFingerprint:       "fp:cname:fp",
					RecordType:                  "CNAME",
					TargetFingerprints:          []string{"fp:tgt:1"},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				got := buildGCPDNSItem(intent, env, tc.rec, tc.idx)
				if got.zoneUnresolved != tc.wantZoneUnresolved {
					t.Fatalf("zoneUnresolved = %v, want %v", got.zoneUnresolved, tc.wantZoneUnresolved)
				}
				if got.targetMissing != tc.wantTargetMissing {
					t.Fatalf("targetMissing = %v, want %v", got.targetMissing, tc.wantTargetMissing)
				}
				if got.targetAmbig != tc.wantTargetAmbig {
					t.Fatalf("targetAmbig = %v, want %v", got.targetAmbig, tc.wantTargetAmbig)
				}
				if got.record.TargetCloudResourceUID != tc.wantTargetUID {
					t.Fatalf("TargetCloudResourceUID = %q, want %q", got.record.TargetCloudResourceUID, tc.wantTargetUID)
				}
			})
		}
	})
}

func TestExpandGCPProviderAccountAliasesOrderAndEarlyReturn(t *testing.T) {
	t.Parallel()

	t.Run("no GCP accounts returns original slice untouched", func(t *testing.T) {
		t.Parallel()
		in := []providerAccountKey{
			{provider: providerAWS, accountID: "z-acct"},
			{provider: providerAWS, accountID: "a-acct"},
		}
		got := expandGCPProviderAccountAliases(in, nil)
		if !reflect.DeepEqual(got, in) {
			t.Fatalf("expandGCPProviderAccountAliases() = %#v, want %#v", got, in)
		}
	})

	t.Run("mixed providers and multiple GCP aliases sort by provider then accountID", func(t *testing.T) {
		t.Parallel()
		zoneEnv := gcpResourceFact("f-zone", "demo-proj", "dns.googleapis.com/ManagedZone", gcpPlaintextZone, map[string]any{
			"project_number": "123456789",
			"ancestors":      []string{"projects/zzz-alias"},
		})
		in := []providerAccountKey{
			{provider: providerGCP, accountID: "demo-proj"},
			{provider: providerAzure, accountID: "sub-2"},
			{provider: providerAWS, accountID: "acct-9"},
			{provider: providerAzure, accountID: "sub-1"},
		}
		got := expandGCPProviderAccountAliases(in, []facts.Envelope{zoneEnv})
		want := []providerAccountKey{
			{provider: providerAWS, accountID: "acct-9"},
			{provider: providerAzure, accountID: "sub-1"},
			{provider: providerAzure, accountID: "sub-2"},
			{provider: providerGCP, accountID: "123456789"},
			{provider: providerGCP, accountID: "demo-proj"},
			{provider: providerGCP, accountID: "zzz-alias"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("expandGCPProviderAccountAliases() = %#v, want %#v", got, want)
		}
	})
}

func TestGCPTargetIndexAndResolveEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("indexGCPTarget rejects invalid storage bucket names", func(t *testing.T) {
		t.Parallel()
		proj := "demo-proj"
		idx := newResourceJoinIndex()
		for _, fullName := range []string{
			"my-bucket",
			gcpStorageBucketPrefix,
			gcpStorageBucketPrefix + "my-bucket/nested",
		} {
			idx.indexGCPTarget(gcpv1.Resource{
				FullResourceName: fullName,
				AssetType:        gcpAssetStorageBucket,
				ProjectID:        &proj,
			})
		}
		if len(idx.gcpBuckets) != 0 {
			t.Fatalf("gcpBuckets = %#v, want empty map for invalid bucket full names", idx.gcpBuckets)
		}
	})

	t.Run("recordGCPZoneProjectKeys avoids self-aliases and gcpLookupProjectKeys handles blank projects", func(t *testing.T) {
		t.Parallel()
		idx := newResourceJoinIndex()
		idx.recordGCPZoneProjectKeys("zone-1", []string{"demo-proj", "123456789"})
		if _, self := idx.gcpProjectAliases["demo-proj"]["demo-proj"]; self {
			t.Fatalf("gcpProjectAliases[demo-proj] unexpectedly contains self-alias")
		}
		if _, ok := idx.gcpProjectAliases["demo-proj"]["123456789"]; !ok {
			t.Fatalf("gcpProjectAliases[demo-proj] missing alias 123456789")
		}

		got := idx.gcpLookupProjectKeys("demo-proj", "")
		want := []string{"123456789", "demo-proj"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("gcpLookupProjectKeys(demo-proj, '') = %#v, want %#v", got, want)
		}
		if gotBlank := idx.gcpLookupProjectKeys("", ""); len(gotBlank) != 0 {
			t.Fatalf("gcpLookupProjectKeys('', '') = %#v, want empty", gotBlank)
		}
		if gotUnderscore := idx.gcpLookupProjectKeys("_", ""); len(gotUnderscore) != 0 {
			t.Fatalf("gcpLookupProjectKeys('_', '') = %#v, want empty", gotUnderscore)
		}
	})

	t.Run("resolveGCPTargetUID handles empty inputs and non-storage hosts", func(t *testing.T) {
		t.Parallel()
		idx := newResourceJoinIndex()
		idx.indexEnvelope(gcpResourceFact("f-bucket", "demo-proj", gcpAssetStorageBucket, gcpBucketName, nil))

		if uid, ambig := idx.resolveGCPTargetUID(nil, "www.example.com.", []string{gcpStorageCNAMEHost}); uid != "" || ambig {
			t.Fatalf("empty projectKeys: got (%q, %v), want ('', false)", uid, ambig)
		}
		if uid, ambig := idx.resolveGCPTargetUID([]string{"demo-proj"}, "www.example.com.", nil); uid != "" || ambig {
			t.Fatalf("empty hosts: got (%q, %v), want ('', false)", uid, ambig)
		}
		if uid, ambig := idx.resolveGCPTargetUID([]string{"demo-proj"}, "www.example.com.", []string{"other.example.com."}); uid != "" || ambig {
			t.Fatalf("non-storage CNAME with bucket recordName: got (%q, %v), want ('', false)", uid, ambig)
		}
	})

	t.Run("usableGCPProject trims and filters blanks and underscore", func(t *testing.T) {
		t.Parallel()
		if got := usableGCPProject(""); got != "" {
			t.Fatalf("usableGCPProject('') = %q, want ''", got)
		}
		if got := usableGCPProject("  _  "); got != "" {
			t.Fatalf("usableGCPProject('  _  ') = %q, want ''", got)
		}
		if got := usableGCPProject(" demo-proj "); got != "demo-proj" {
			t.Fatalf("usableGCPProject(' demo-proj ') = %q, want demo-proj", got)
		}
	})
}
