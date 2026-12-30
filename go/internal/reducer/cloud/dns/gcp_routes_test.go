// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

const (
	gcpBucketName     = "//storage.googleapis.com/projects/_/buckets/www.example.com"
	gcpAppEngineName  = "//appengine.googleapis.com/apps/demo-proj"
	gcpAppEngineAsset = "appengine.googleapis.com/Application"
)

func gcpResourceFact(id, project, asset, fullName string, attrs map[string]any) facts.Envelope {
	payload := map[string]any{"full_resource_name": fullName, "asset_type": asset, "project_id": project, "location": "global"}
	if attrs != nil {
		payload["attributes"] = attrs
	}
	return facts.Envelope{
		FactID: id, ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
		FactKind: cloud.GCPCloudResourceFactKind, SchemaVersion: cloud.GCPCloudResourceSchemaVersion, Payload: payload,
	}
}

// routeGCPRecord runs the production handler over the demo zone, extra GCP
// resources, and one record, and returns the record and its ROUTES_TO edges.
func routeGCPRecord(t *testing.T, record map[string]any, resources ...facts.Envelope) (string, []map[string]any) {
	t.Helper()
	payload := map[string]any{"managed_zone_full_resource_name": gcpPlaintextZone, "managed_zone_project_id": "demo-proj", "record_name_fingerprint": "fp:rec:1"}
	for k, v := range record {
		payload[k] = v
	}
	envelopes := append([]facts.Envelope{
		gcpResourceFact("f-zone", "demo-proj", "dns.googleapis.com/ManagedZone", gcpPlaintextZone, nil),
		{
			FactID: "f-rec", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen, FactKind: cloud.GCPDNSRecordFactKind,
			SchemaVersion: cloud.GCPDNSRecordSchemaVersion, Payload: payload,
		},
	}, resources...)
	store := &stubDNSStore{}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: envelopes}, Store: store, GraphWriter: graph,
		ReadinessLookup: readyAllCloudResources(gcpPlaintextScope, gcpPlaintextGen),
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-gcp-routes", Domain: reducercontract.DomainDNSRecordMaterialization,
		ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(store.replacedRecords) != 1 {
		t.Fatalf("records = %d, want 1", len(store.replacedRecords))
	}
	var routes []map[string]any
	for _, edge := range graph.edges {
		if edge["relationship_type"] == string(edgetype.RoutesTo) {
			routes = append(routes, edge)
		}
	}
	return store.replacedRecords[0].TargetCloudResourceUID, routes
}

func TestGCPDNSRoutesStorageCNAMEToTheNamedBucket(t *testing.T) {
	t.Parallel()
	bucketUID := payloadcore.CloudResourceUID("demo-proj", "global", "storage.googleapis.com/Bucket", gcpBucketName)
	target, routes := routeGCPRecord(t, map[string]any{
		"record_type": "CNAME", "record_name": "www.example.com.", "targets": []string{"c.storage.googleapis.com."},
	}, gcpResourceFact("f-bucket", "demo-proj", "storage.googleapis.com/Bucket", gcpBucketName, nil))
	if target != bucketUID || len(routes) != 1 || routes[0]["target_uid"] != bucketUID {
		t.Fatalf("target = %q routes = %v, want ROUTES_TO the www.example.com bucket", target, routes)
	}
}

func TestGCPDNSRoutesCNAMEToTheAppEngineDefaultHostname(t *testing.T) {
	t.Parallel()
	appUID := payloadcore.CloudResourceUID("demo-proj", "global", gcpAppEngineAsset, gcpAppEngineName)
	target, routes := routeGCPRecord(t, map[string]any{
		"record_type": "CNAME", "record_name": "app.example.com.", "targets": []string{"Demo-Proj.appspot.com."},
	}, gcpResourceFact("f-app", "demo-proj", gcpAppEngineAsset, gcpAppEngineName, map[string]any{"default_hostname": "demo-proj.appspot.com"}))
	if target != appUID || len(routes) != 1 {
		t.Fatalf("target = %q routes = %v, want ROUTES_TO the App Engine application", target, routes)
	}
}

func TestGCPDNSWritesNoRoutesWithoutExactPlaintextEvidence(t *testing.T) {
	t.Parallel()
	bucket := gcpResourceFact("f-bucket", "demo-proj", "storage.googleapis.com/Bucket", gcpBucketName, nil)
	app := gcpResourceFact("f-app", "demo-proj", gcpAppEngineAsset, gcpAppEngineName, map[string]any{"default_hostname": "demo-proj.appspot.com"})
	twin := gcpResourceFact("f-twin", "demo-proj", gcpAppEngineAsset, gcpAppEngineName+"-twin", map[string]any{"default_hostname": "demo-proj.appspot.com"})
	otherProject := gcpResourceFact("f-other", "other-proj", gcpAppEngineAsset, "//appengine.googleapis.com/apps/other", map[string]any{"default_hostname": "other.appspot.com"})
	cases := map[string]struct {
		record    map[string]any
		resources []facts.Envelope
	}{
		"fingerprinted targets": {map[string]any{"record_type": "CNAME", "target_fingerprints": []string{"fp:t"}}, []facts.Envelope{bucket}},
		"bucket name differs":   {map[string]any{"record_type": "CNAME", "record_name": "api.example.com.", "targets": []string{"c.storage.googleapis.com."}}, []facts.Envelope{bucket}},
		"shared google host":    {map[string]any{"record_type": "CNAME", "record_name": "app.example.com.", "targets": []string{"ghs.googlehosted.com."}}, []facts.Envelope{app}},
		"two apps one hostname": {map[string]any{"record_type": "CNAME", "record_name": "app.example.com.", "targets": []string{"demo-proj.appspot.com."}}, []facts.Envelope{app, twin}},
		"other project":         {map[string]any{"record_type": "CNAME", "record_name": "app.example.com.", "targets": []string{"other.appspot.com."}}, []facts.Envelope{otherProject}},
		"TXT record":            {map[string]any{"record_type": "TXT", "record_name": "www.example.com.", "targets": []string{"c.storage.googleapis.com."}}, []facts.Envelope{bucket}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if target, routes := routeGCPRecord(t, tc.record, tc.resources...); target != "" || len(routes) != 0 {
				t.Fatalf("target = %q routes = %v, want no ROUTES_TO", target, routes)
			}
		})
	}
}

func TestGCPDNSRoutesRealCollectorAppEngineAndBucketPayloads(t *testing.T) {
	t.Parallel()

	const (
		realAppName    = "//appengine.googleapis.com/apps/demo-app"
		realBucketName = "//storage.googleapis.com/projects/_/buckets/demo-bucket"
		projectNumber  = "123456789"
	)
	zone := gcpResourceFact("f-zone", "demo-proj", "dns.googleapis.com/ManagedZone", gcpPlaintextZone, map[string]any{
		"project_number": projectNumber,
	})
	app := gcpResourceFact("f-app", "", gcpAppEngineAsset, realAppName, map[string]any{
		"default_hostname": "demo-app.appspot.com",
		"project_number":   projectNumber,
	})
	bucket := gcpResourceFact("f-bucket", "_", "storage.googleapis.com/Bucket", realBucketName, map[string]any{
		"project_number": projectNumber,
	})
	otherBucket := gcpResourceFact("f-bucket-other", "_", "storage.googleapis.com/Bucket", realBucketName, map[string]any{
		"project_number": "999999999",
	})
	orphanBucket := gcpResourceFact("f-bucket-orphan", "_", "storage.googleapis.com/Bucket", realBucketName, nil)

	run := func(record map[string]any, resources ...facts.Envelope) (string, []map[string]any) {
		payload := map[string]any{
			"managed_zone_full_resource_name": gcpPlaintextZone,
			"managed_zone_project_id":         "demo-proj",
			"record_name_fingerprint":         "fp:rec:real",
		}
		for k, v := range record {
			payload[k] = v
		}
		envelopes := append([]facts.Envelope{
			zone,
			{
				FactID: "f-rec", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
				FactKind: cloud.GCPDNSRecordFactKind, SchemaVersion: cloud.GCPDNSRecordSchemaVersion,
				Payload: payload,
			},
		}, resources...)
		store := &stubDNSStore{}
		graph := &stubGraphWriter{}
		handler := Handler{
			FactLoader:      stubFactLoader{envelopes: envelopes},
			Store:           store,
			GraphWriter:     graph,
			ReadinessLookup: readyAllCloudResources(gcpPlaintextScope, gcpPlaintextGen),
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-gcp-real", Domain: reducercontract.DomainDNSRecordMaterialization,
			ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		var routes []map[string]any
		for _, edge := range graph.edges {
			if edge["relationship_type"] == string(edgetype.RoutesTo) {
				routes = append(routes, edge)
			}
		}
		return store.replacedRecords[0].TargetCloudResourceUID, routes
	}

	t.Run("app engine empty project_id joins via project_number and preserves empty-project UID", func(t *testing.T) {
		t.Parallel()
		wantUID := payloadcore.CloudResourceUID("", "global", gcpAppEngineAsset, realAppName)
		target, routes := run(map[string]any{
			"record_type": "CNAME", "record_name": "app.example.com.", "targets": []string{"demo-app.appspot.com."},
		}, app)
		if target != wantUID || len(routes) != 1 || routes[0]["target_uid"] != wantUID {
			t.Fatalf("target = %q routes = %v, want %q", target, routes, wantUID)
		}
	})

	t.Run("storage bucket underscore project_id joins via project_number and preserves underscore UID", func(t *testing.T) {
		t.Parallel()
		wantUID := payloadcore.CloudResourceUID("_", "global", "storage.googleapis.com/Bucket", realBucketName)
		target, routes := run(map[string]any{
			"record_type": "CNAME", "record_name": "demo-bucket.", "targets": []string{"c.storage.googleapis.com."},
		}, bucket)
		if target != wantUID || len(routes) != 1 || routes[0]["target_uid"] != wantUID {
			t.Fatalf("target = %q routes = %v, want %q", target, routes, wantUID)
		}
	})

	t.Run("storage bucket in different project_number does not join", func(t *testing.T) {
		t.Parallel()
		if target, routes := run(map[string]any{
			"record_type": "CNAME", "record_name": "demo-bucket.", "targets": []string{"c.storage.googleapis.com."},
		}, otherBucket); target != "" || len(routes) != 0 {
			t.Fatalf("target = %q routes = %v, want no ROUTES_TO across projects", target, routes)
		}
	})

	t.Run("storage bucket with underscore project_id and no project metadata fails closed", func(t *testing.T) {
		t.Parallel()
		if target, routes := run(map[string]any{
			"record_type": "CNAME", "record_name": "demo-bucket.", "targets": []string{"c.storage.googleapis.com."},
		}, orphanBucket); target != "" || len(routes) != 0 {
			t.Fatalf("target = %q routes = %v, want fail-closed empty ROUTES_TO", target, routes)
		}
	})
}

func TestGCPDNSPendingSiblingScopeDetectedByNumericProjectNumberAlias(t *testing.T) {
	t.Parallel()

	const (
		realBucketName = "//storage.googleapis.com/projects/_/buckets/demo-bucket"
		projectNumber  = "123456789"
	)
	zone := gcpResourceFact("f-zone", "demo-proj", "dns.googleapis.com/ManagedZone", gcpPlaintextZone, map[string]any{
		"project_number": projectNumber,
	})
	dnsRec := facts.Envelope{
		FactID: "f-rec", ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
		FactKind: cloud.GCPDNSRecordFactKind, SchemaVersion: cloud.GCPDNSRecordSchemaVersion,
		Payload: map[string]any{
			"managed_zone_full_resource_name": gcpPlaintextZone,
			"managed_zone_project_id":         "demo-proj",
			"record_name_fingerprint":         "fp:rec:alias",
			"record_type":                     "CNAME",
			"record_name":                     "demo-bucket.",
			"targets":                         []string{"c.storage.googleapis.com."},
		},
	}
	bucketPayload, err := json.Marshal(map[string]any{
		"full_resource_name": realBucketName,
		"asset_type":         "storage.googleapis.com/Bucket",
		"project_id":         "_",
		"location":           "global",
		"attributes":         map[string]any{"ancestors": []string{"projects/" + projectNumber}},
	})
	if err != nil {
		t.Fatalf("marshal bucket payload: %v", err)
	}

	store := &stubDNSStore{
		siblingScopes: map[string][]clouddns.AccountSiblingScope{
			"gcp:" + projectNumber: {{
				ScopeID:           "scope:gcp-buckets",
				GenerationPending: true,
			}},
		},
		accountResources: map[string][]clouddns.AccountResourceFact{
			"gcp:" + projectNumber: {{
				ScopeID:      "scope:gcp-buckets",
				GenerationID: "gen-buckets-1",
				FactKind:     cloud.GCPCloudResourceFactKind,
				Payload:      bucketPayload,
			}},
		},
	}
	graph := &stubGraphWriter{}
	handler := Handler{
		FactLoader:      stubFactLoader{envelopes: []facts.Envelope{zone, dnsRec}},
		Store:           store,
		GraphWriter:     graph,
		ReadinessLookup: readyAllCloudResources(gcpPlaintextScope, gcpPlaintextGen),
	}
	intent := reducercontract.Intent{
		IntentID: "i-gcp-sibling-alias", Domain: reducercontract.DomainDNSRecordMaterialization,
		ScopeID: gcpPlaintextScope, GenerationID: gcpPlaintextGen,
	}

	_, err = handler.Handle(context.Background(), intent)
	var notReady dnsRecordNodesNotReadyError
	if !errors.As(err, &notReady) || notReady.pendingCount != 1 {
		t.Fatalf("Handle() error = %v, want dnsRecordNodesNotReadyError with pendingCount=1", err)
	}
	if store.replaceCalls != 0 {
		t.Fatalf("replaceCalls = %d, want 0 while numeric-project sibling scope is pending", store.replaceCalls)
	}

	store.siblingScopes["gcp:"+projectNumber][0].GenerationPending = false
	store.siblingScopes["gcp:"+projectNumber][0].GenerationActive = true
	store.siblingScopes["gcp:"+projectNumber][0].NodesCommitted = true

	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() after sibling commit error = %v", err)
	}
	wantUID := payloadcore.CloudResourceUID("_", "global", "storage.googleapis.com/Bucket", realBucketName)
	if len(store.replacedRecords) != 1 || store.replacedRecords[0].TargetCloudResourceUID != wantUID {
		t.Fatalf("records = %+v, want TargetCloudResourceUID %q", store.replacedRecords, wantUID)
	}
}
