// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factdecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// invalidFieldQuarantineCase is one value-rejection probe through the full
// dead-letter seam: schemadecode Decode* (pinned SDK) ->
// factdecode.PartitionDecodeFailures -> factdecode.RecordQuarantinedFacts.
// The payload is valid except for one present-but-rejected value, so the
// ONLY reason to quarantine is that field — the quarantine must name it,
// never an empty string.
type invalidFieldQuarantineCase struct {
	name      string
	kind      string
	factID    string
	domain    reducercontract.Domain
	payload   map[string]any
	decode    func(facts.Envelope) error
	wantField string
}

func invalidFieldQuarantineCases() []invalidFieldQuarantineCase {
	return []invalidFieldQuarantineCase{
		{
			name:   "observability contact point blank uid",
			kind:   factschema.FactKindObservabilityContactPoint,
			factID: "fact-obs-contact-point-blank-uid",
			domain: reducercontract.DomainObservabilityCoverageMaterialization,
			payload: map[string]any{
				"source_instance_id": "graf-1",
				"contact_point_uid":  "   ",
			},
			decode: func(env facts.Envelope) error {
				_, err := DecodeObservabilityContactPoint(env)
				return err
			},
			wantField: "contact_point_uid",
		},
		{
			name:   "codegraph file wrong type",
			kind:   factschema.FactKindCodegraphFile,
			factID: "fact-codegraph-file-wrong-type",
			domain: reducercontract.DomainCodeCallMaterialization,
			payload: map[string]any{
				"repo_id":          "repo-1",
				"relative_path":    42,
				"parsed_file_data": map[string]any{},
			},
			decode: func(env facts.Envelope) error {
				_, err := DecodeCodegraphFile(env)
				return err
			},
			wantField: "relative_path",
		},
		{
			name:   "cloud security finding invalid enum",
			kind:   factschema.FactKindCloudSecurityFinding,
			factID: "fact-cloud-security-finding-bad-enum",
			domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			payload: map[string]any{
				"provider":       "aws",
				"source_service": "inspector2",
				"account_id":     "123456789012",
				"region":         "us-east-1",
				"finding_id":     "insp-001",
				"dedup_key":      "arn:aws:inspector2:us-east-1:123456789012:finding/insp-001",
				"finding_type":   "PACKAGE_VULNERABILITY",
				"severity_label": "EXTREME",
				"record_state":   "ACTIVE",
			},
			decode: func(env facts.Envelope) error {
				_, err := DecodeCloudSecurityFinding(env)
				return err
			},
			wantField: "severity_label",
		},
		{
			name:   "aws service attempt invalid outcome",
			kind:   factschema.FactKindAWSServiceAttempt,
			factID: "fact-aws-service-attempt-bad-outcome",
			domain: reducercontract.DomainAWSResourceMaterialization,
			payload: map[string]any{
				"account_id":   "123456789012",
				"region":       "us-east-1",
				"service_kind": "guardduty",
				"outcome":      "partial",
			},
			decode: func(env facts.Envelope) error {
				_, err := DecodeAWSServiceAttempt(env)
				return err
			},
			wantField: "outcome",
		},
	}
}

// quarantineTestWriter is an in-memory factdecode.QuarantinedFactWriter that
// records the batches RecordQuarantinedFacts hands off, without a live
// Postgres connection.
type quarantineTestWriter struct {
	batches [][]factdecode.QuarantinedFactRecord
}

func (w *quarantineTestWriter) WriteQuarantinedFacts(_ context.Context, records []factdecode.QuarantinedFactRecord) error {
	cp := make([]factdecode.QuarantinedFactRecord, len(records))
	copy(cp, records)
	w.batches = append(w.batches, cp)
	return nil
}

// TestInvalidFieldDeadLetterNamesField proves the decode half of the Wave 2A
// acceptance criterion (issue #12437): a present-but-rejected value on any
// of the four families dead-letters as input_invalid naming the offending
// field, verified against the pinned SDK version in go.mod. Before the
// rc.30 bump these quarantines carried an empty Field.
func TestInvalidFieldDeadLetterNamesField(t *testing.T) {
	t.Parallel()

	cases := invalidFieldQuarantineCases()
	if got, want := len(cases), 4; got != want {
		t.Fatalf("invalid field quarantine cases = %d, want %d", got, want)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := facts.Envelope{
				FactID:        tc.factID,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       tc.payload,
			}
			err := tc.decode(env)
			if err == nil {
				t.Fatalf("%s: decode error = nil, want input_invalid quarantine for %q", tc.kind, tc.wantField)
			}
			requireInputInvalidQuarantine(t, err, tc.kind, tc.wantField)
			if !strings.Contains(err.Error(), ": invalid field "+strconv.Quote(tc.wantField)) {
				t.Fatalf("%s: decode error = %q, want %q wording", tc.kind, err.Error(), ": invalid field "+strconv.Quote(tc.wantField))
			}
			if strings.Contains(err.Error(), "missing required field") {
				t.Fatalf("%s: decode error = %q, want no %q wording", tc.kind, err.Error(), "missing required field")
			}
		})
	}
}

// TestInvalidFieldQuarantinePersistsMissingField proves the persistence half
// of the Wave 2A acceptance criterion (issue #12437): routing the four
// invalid-field decodes through PartitionDecodeFailures and
// RecordQuarantinedFacts yields a QuarantinedFact naming the field, a
// persisted reducer_input_invalid_facts row carrying MissingField, and a
// structured slog record with a non-empty missing_field. Not parallel: it
// captures the process-wide slog default to inspect the log line.
func TestInvalidFieldQuarantinePersistsMissingField(t *testing.T) {
	for _, tc := range invalidFieldQuarantineCases() {
		t.Run(tc.name, func(t *testing.T) {
			env := facts.Envelope{
				FactID:        tc.factID,
				FactKind:      tc.kind,
				SchemaVersion: "1.0.0",
				Payload:       tc.payload,
			}
			err := tc.decode(env)
			if err == nil {
				t.Fatalf("%s: decode error = nil, want input_invalid quarantine for %q", tc.kind, tc.wantField)
			}
			quarantined, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil || !ok {
				t.Fatalf("%s: PartitionDecodeFailures = (quarantined=%v, fatal=%v), want (true, nil)", tc.kind, ok, fatal)
			}
			if quarantined.Field != tc.wantField {
				t.Fatalf("%s: QuarantinedFact.Field = %q, want %q", tc.kind, quarantined.Field, tc.wantField)
			}

			logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, nil)
			})

			writer := &quarantineTestWriter{}
			ctx := factdecode.WithQuarantineWriter(context.Background(), writer)
			count := factdecode.RecordQuarantinedFacts(ctx, nil, tc.domain, "scope-1", "gen-1", []factdecode.QuarantinedFact{quarantined})
			if count != 1 {
				t.Fatalf("%s: RecordQuarantinedFacts() count = %d, want 1", tc.kind, count)
			}
			if len(writer.batches) != 1 || len(writer.batches[0]) != 1 {
				t.Fatalf("%s: writer observed %v, want one batch of one record", tc.kind, writer.batches)
			}
			if got := writer.batches[0][0].MissingField; got != tc.wantField {
				t.Fatalf("%s: durable row MissingField = %q, want %q", tc.kind, got, tc.wantField)
			}
			if want := "missing_field=" + tc.wantField; !strings.Contains(logs.String(), want) {
				t.Fatalf("%s: slog output %q does not contain %q", tc.kind, logs.String(), want)
			}
		})
	}
}
