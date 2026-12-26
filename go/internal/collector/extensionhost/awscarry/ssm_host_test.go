// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ssmHostInventoryService is the allowed_services name the satellite stamps
// on the loader-failed warning when its DescribeInstanceInformation
// discovery call fails (eshu-collector-aws-cloud a9f985e,
// internal/live/loader_warnings.go loaderFailedObservation).
const ssmHostInventoryService = "ssm_host_inventory"

var ssmHostKinds = []string{"aws_ssm_host_application", "aws_ssm_host_platform"}

// ssmDiscoveryThrottledWarning is the aws_warning the satellite emits for a
// throttled discovery call: loader_failed, effect loader-failed, the
// throttled class, and the provider error code.
func ssmDiscoveryThrottledWarning(t *testing.T, region string) facts.Envelope {
	t.Helper()
	service, class := ssmHostInventoryService, awsv1.ErrorClassThrottled
	message := ssmHostInventoryService + "/" + region + " loader failed (throttled)"
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: region, ServiceKind: &service,
		WarningKind: awsv1.WarningKindLoaderFailed, ErrorClass: &class,
		Message: &message,
		Attributes: map[string]any{
			"operation": "Load", "resource": "region:" + region,
			"effect": "loader-failed", "error_code": "ThrottlingException",
		},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn-ssm-" + region,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: "aws", FactKey: "warn-ssm", URI: "aws://warn", RecordID: ssmHostInventoryService + ":" + region,
		},
		Payload: payload,
	})
}

// ssmHostPayloads returns the application and platform payloads the
// satellite builds for one host (NewSSMHostApplicationFact,
// NewSSMHostPlatformFact): no service_kind and no source_service.
func ssmHostPayloads(region, instanceID string) (application, platform map[string]any) {
	application = map[string]any{
		"partition": "aws", "account_id": "123456789012", "region": region, "instance_id": instanceID,
		"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0.0",
		"capture_time": "2026-11-30T08:00:00Z", "collector_instance_id": "collector-1",
		"name": "example-agent", "version": "1.0.0",
	}
	platform = map[string]any{
		"partition": "aws", "account_id": "123456789012", "region": region, "instance_id": instanceID,
		"resource_type": "AWS::EC2::Instance", "source_type": "describe_instance_information",
		"observation_time": "2026-11-30T08:01:00Z", "collector_instance_id": "collector-1",
		"platform_type": "Linux",
	}
	return application, platform
}

// ssmHostEnvelopes builds a claim's own SSM host facts for one host.
func ssmHostEnvelopes(region, instanceID string) []facts.Envelope {
	return ssmHostEnvelopesWith(region, instanceID, nil)
}

// ssmHostEnvelopesWith builds a claim's own SSM host facts for one host and
// adds extra top-level payload keys the satellite does not write, such as a
// stray service_kind.
func ssmHostEnvelopesWith(region, instanceID string, extra map[string]any) []facts.Envelope {
	application, platform := ssmHostPayloads(region, instanceID)
	for key, value := range extra {
		application[key], platform[key] = value, value
	}
	out := make([]facts.Envelope, 0, 2)
	for kind, payload := range map[string]map[string]any{
		"aws_ssm_host_application": application, "aws_ssm_host_platform": platform,
	} {
		key := kind + ":" + region + ":" + instanceID
		out = append(out, envelopeFor(sdkcollector.Fact{
			Kind: kind, SchemaVersion: "1.0.0", StableKey: key,
			SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
			SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://ssm", RecordID: key},
			Payload:   payload,
		}))
	}
	return out
}

// TestSSMHostKindsAreExcludedForPerHostSupersession pins the reason the SSM
// host kinds are not carried (eshu-hq/eshu#12586). The live claim path does
// emit them, under the opt-in ssm_host_inventory service, so the reason must
// not say otherwise. The ground is reducer/ssmhost's per-host supersession,
// which keeps committed truth through a generation with no host rows.
func TestSSMHostKindsAreExcludedForPerHostSupersession(t *testing.T) {
	t.Parallel()
	// The full text, not a fragment: a reason that names reducer/ssmhost but
	// states a different ground must fail here, so any reword is deliberate.
	const wantSSMHostExclusion = "per-host supersession in reducer/ssmhost keeps committed truth through a generation with no host rows; a carried row would restate a host the claim did not admit"
	for _, kind := range ssmHostKinds {
		rule, ok := kindRules[kind]
		if !ok || rule.key != "" {
			t.Fatalf("kind %q rule = %+v (present=%v), want excluded", kind, rule, ok)
		}
		if strings.Contains(rule.exclusion, "not emitted") {
			t.Errorf("kind %q exclusion %q repeats the stale premise; the live claim path emits it (#12586)", kind, rule.exclusion)
		}
		if rule.exclusion != wantSSMHostExclusion {
			t.Errorf("kind %q exclusion = %q, want the per-host supersession ground %q; rewording it is a deliberate decision under #12586",
				kind, rule.exclusion, wantSSMHostExclusion)
		}
	}
}

// TestSSMHostSchemasDeclareNoServiceKey keeps the payload shape the
// exclusion was decided against. A schema that gains a service key does not
// make these kinds carryable: carrying would restate hosts the claim did not
// admit, so the change must be decided again under #12586. It checks the
// pinned factschema module, which may ship no schema for these kinds yet, and
// the in-repo schema files.
func TestSSMHostSchemasDeclareNoServiceKey(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu-sdk/factschema")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("resolve eshu-sdk/factschema module dir: %v", err)
	}
	schemaDir := filepath.Join(strings.TrimSpace(string(out)), "schema")
	var unpinned []string
	for _, kind := range ssmHostKinds {
		properties := map[string]map[string]json.RawMessage{}
		if fields, pinned := schemaFields(t, kind); pinned {
			declared := map[string]json.RawMessage{}
			for name := range fields {
				declared[name] = nil
			}
			properties["pinned factschema module"] = declared
		} else {
			unpinned = append(unpinned, kind)
		}
		path := filepath.Join(schemaDir, kind+".v1.schema.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read in-repo schema for %q: %v", kind, err)
		}
		var schema struct {
			Required   []string                   `json:"required"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if !slices.Contains(schema.Required, regionField) {
			t.Errorf("in-repo schema for %q no longer requires %q", kind, regionField)
		}
		properties["in-repo schema"] = schema.Properties
		for origin, declared := range properties {
			for _, key := range []ServiceKey{ServiceKeyServiceKind, ServiceKeySourceService} {
				if _, found := declared[string(key)]; found {
					t.Errorf("%s for %q now declares %q; revisit eshu-hq/eshu#12586", origin, kind, key)
				}
			}
		}
	}
	if len(unpinned) > 0 {
		t.Logf("pinned factschema module ships no schema for %v; only the in-repo schema half was asserted for them", unpinned)
	}
}

// TestDecideSlicesKeepsSSMDiscoveryThrottleSlice proves a throttled
// ssm_host_inventory discovery call still yields its slice, so the carry
// decision and its "slice decided" log record see the failure. Own SSM host
// rows never own the slice, in its region or another, and not even when a row
// carries a stray top-level service_kind of ssm_host_inventory: the SSM kinds
// have no service key in the carry map, so classification is by kind.
func TestDecideSlicesKeepsSSMDiscoveryThrottleSlice(t *testing.T) {
	t.Parallel()
	envelopes := []facts.Envelope{ssmDiscoveryThrottledWarning(t, "us-east-1")}
	envelopes = append(envelopes, ssmHostEnvelopes("us-west-2", "i-00000000000000002")...)
	envelopes = append(envelopes, ssmHostEnvelopes("us-east-1", "i-00000000000000003")...)
	envelopes = append(envelopes, ssmHostEnvelopesWith("us-east-1", "i-00000000000000004",
		map[string]any{string(ServiceKeyServiceKind): ssmHostInventoryService})...)
	got, rejected := DecideSlices(envelopes)
	if rejected != 0 {
		t.Fatalf("rejected = %d, want 0", rejected)
	}
	want := []Slice{{
		ServiceKind: ssmHostInventoryService, Region: "us-east-1",
		ErrorClass: awsv1.ErrorClassThrottled, ErrorCode: "ThrottlingException",
	}}
	if !slices.Equal(got, want) {
		t.Fatalf("DecideSlices() = %+v, want %+v", got, want)
	}
}

// selectorStore is a Store that answers the way the SQL reader does: it
// returns only predecessor rows whose kind is selected, whose selected
// service field equals a slice's service, and whose region is the slice's
// region or the global region. fakeStore ignores selectors, so it cannot
// prove a kind stays out.
type selectorStore struct {
	fakeStore
	rows []StoredFact
}

func (s *selectorStore) ReadCarrySource(ctx context.Context, query SourceQuery) (Source, error) {
	if _, err := s.fakeStore.ReadCarrySource(ctx, query); err != nil {
		return Source{}, err
	}
	keys := make(map[string]string, len(query.Selectors))
	for _, selector := range query.Selectors {
		keys[selector.FactKind] = selector.ServiceKeyField
	}
	source := Source{GenerationID: "gen-old"}
	for _, row := range s.rows {
		key, selected := keys[row.FactKind]
		if !selected {
			continue
		}
		service, _ := row.Payload[key].(string)
		region, _ := row.Payload[regionField].(string)
		for index, slice := range query.Slices {
			if service == slice.ServiceKind && (region == slice.Region || region == query.GlobalRegion) {
				row.SliceIndex = index
				source.Facts = append(source.Facts, row)
				break
			}
		}
	}
	return source, nil
}

// ssmPredecessorRows is the predecessor generation: one host's application
// and platform rows as the satellite writes them, an application row with a
// stray top-level service_kind, and one guardduty detector.
func ssmPredecessorRows() []StoredFact {
	application, platform := ssmHostPayloads("us-east-1", "i-00000000000000001")
	stray, _ := ssmHostPayloads("us-east-1", "i-00000000000000009")
	stray[string(ServiceKeyServiceKind)] = ssmHostInventoryService
	observed := testObservedAt.Add(-time.Hour)
	row := func(kind, key string, payload map[string]any) StoredFact {
		return StoredFact{
			FactKind: kind, StableFactKey: key, SchemaVersion: "1.0.0", SourceConfidence: "reported",
			SourceSystem: "aws", SourceFactKey: key, ObservedAt: observed, Payload: payload,
		}
	}
	return []StoredFact{
		row("aws_ssm_host_application", "app-1", application),
		row("aws_ssm_host_platform", "platform-1", platform),
		row("aws_ssm_host_application", "app-stray", stray),
		row("aws_resource", "detector-1", map[string]any{"service_kind": "guardduty", "region": "us-east-1"}),
	}
}

// TestCarryDropsSSMHostRowsOnDiscoveryThrottle proves the #12586 ruling: a
// claim whose ssm_host_inventory discovery call was throttled carries none
// of the predecessor's SSM host rows. The reader is never asked for the SSM
// kinds, the slice reports no_source_rows, and no verification writer is
// armed. The guardduty case is the control that the store does carry a
// selected kind.
func TestCarryDropsSSMHostRowsOnDiscoveryThrottle(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		warning     func(*testing.T) facts.Envelope
		wantKeys    []string
		wantOutcome string
	}{
		"ssm discovery throttled": {
			warning:     func(t *testing.T) facts.Envelope { return ssmDiscoveryThrottledWarning(t, "us-east-1") },
			wantOutcome: OutcomeNoSourceRows,
		},
		"guardduty throttled control": {
			warning: func(t *testing.T) facts.Envelope {
				return warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")
			},
			wantKeys: []string{"detector-1"}, wantOutcome: OutcomeCarried,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("carry-ssm"))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			store := &selectorStore{rows: ssmPredecessorRows()}
			carrier, err := NewCarrier(CarrierConfig{
				Store: store, ComponentID: testComponentID, Instruments: inst,
				MaxAge: testMaxAge, Now: func() time.Time { return testObservedAt },
			})
			if err != nil {
				t.Fatalf("NewCarrier() error = %v", err)
			}
			result, err := carrier.Carry(context.Background(), testItem(), []facts.Envelope{tc.warning(t)}, nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if len(store.queries) != 1 {
				t.Fatalf("queries = %d, want 1", len(store.queries))
			}
			for _, selector := range store.queries[0].Selectors {
				if slices.Contains(ssmHostKinds, selector.FactKind) {
					t.Fatalf("reader asked for SSM host kind %q", selector.FactKind)
				}
			}
			var carried []string
			for _, envelope := range result.Facts {
				carried = append(carried, envelope.StableFactKey)
			}
			if !slices.Equal(carried, tc.wantKeys) {
				t.Fatalf("carried %v, want %v", carried, tc.wantKeys)
			}
			if armed := result.StateWriter != nil; armed != (len(tc.wantKeys) > 0) {
				t.Fatalf("StateWriter armed = %v, want %v", armed, len(tc.wantKeys) > 0)
			}
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", tc.wantOutcome); got != 1 {
				t.Fatalf("slices_total{outcome=%s} = %d, want 1", tc.wantOutcome, got)
			}
		})
	}
}
