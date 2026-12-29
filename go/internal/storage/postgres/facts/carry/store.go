// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"go.opentelemetry.io/otel/metric"

	awscarry "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Store reads carry sources from fact_records and re-verifies them inside
// the commit transaction. It implements awscarry.Store.
type Store struct {
	queryer db.Queryer
	// Instruments, when set, counts slices a commit refused because the
	// source moved (outcome source_changed).
	Instruments *telemetry.Instruments
	// Logger, when set, receives one warning per refused commit.
	Logger *slog.Logger
}

var _ awscarry.Store = (*Store)(nil)

// NewStore returns a Store over queryer, the same database the ingestion
// committer writes to.
func NewStore(queryer db.Queryer) (*Store, error) {
	if queryer == nil {
		return nil, errors.New("aws carry-forward store: nil queryer")
	}
	return &Store{queryer: queryer}, nil
}

// ReadCarrySource returns the scope's newest pending or active generation
// other than query.GenerationID, with its rows that match query's slices.
// It returns an empty Source when the scope has no such generation, and a
// Source with no Facts when the generation exists but nothing matches.
func (s *Store) ReadCarrySource(ctx context.Context, query awscarry.SourceQuery) (awscarry.Source, error) {
	if query.ScopeID == "" || query.GenerationID == "" {
		return awscarry.Source{}, errors.New("aws carry-forward source query needs scope and generation ids")
	}
	if len(query.Selectors) == 0 || len(query.Slices) == 0 {
		return awscarry.Source{}, errors.New("aws carry-forward source query needs selectors and slices")
	}
	standardKinds, standardKeys, fixedKinds, fixedServices := splitCarrySelectors(query.Selectors, query.Slices)
	distinctKeys := distinctSorted(standardKeys)
	services := make([]string, len(query.Slices))
	regions := make([]string, len(query.Slices))
	soleLoaders := make([]string, len(query.Slices))
	for i, slice := range query.Slices {
		services[i], regions[i] = slice.ServiceKind, slice.Region
		if slice.SoleLoader {
			soleLoaders[i] = "true"
		} else {
			soleLoaders[i] = "false"
		}
	}
	var (
		rows db.Rows
		err  error
	)
	if len(fixedKinds) == 0 {
		rows, err = s.queryer.QueryContext(ctx, readCarrySourceQuery,
			query.ScopeID, query.GenerationID,
			array.StringArray(standardKinds), array.StringArray(standardKeys),
			array.StringArray(services), array.StringArray(regions),
			query.GlobalRegion, array.StringArray(distinctKeys),
			array.StringArray(soleLoaders),
		)
	} else {
		rows, err = s.queryer.QueryContext(ctx, readCarrySourceFixedServiceQuery,
			query.ScopeID, query.GenerationID,
			array.StringArray(standardKinds), array.StringArray(standardKeys),
			array.StringArray(services), array.StringArray(regions),
			query.GlobalRegion, array.StringArray(distinctKeys),
			array.StringArray(soleLoaders),
			array.StringArray(fixedKinds), array.StringArray(fixedServices),
		)
	}
	if err != nil {
		return awscarry.Source{}, fmt.Errorf("query aws carry-forward source: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var source awscarry.Source
	for rows.Next() {
		var (
			generationID                                  string
			ordinal                                       sql.NullInt64
			kind, stableKey, schemaVersion, confidence    sql.NullString
			sourceSystem, sourceFactKey, sourceURI, recID sql.NullString
			observedAt                                    sql.NullTime
			tombstone                                     sql.NullBool
			payload                                       sql.NullString
		)
		if err := rows.Scan(&generationID, &ordinal, &kind, &stableKey, &schemaVersion, &confidence,
			&sourceSystem, &sourceFactKey, &sourceURI, &recID, &observedAt, &tombstone, &payload); err != nil {
			return awscarry.Source{}, fmt.Errorf("scan aws carry-forward source: %w", err)
		}
		source.GenerationID = generationID
		if !ordinal.Valid {
			continue
		}
		decoded, err := decodePayload(payload.String)
		if err != nil {
			return awscarry.Source{}, fmt.Errorf("decode aws carry-forward payload %s/%s: %w", kind.String, stableKey.String, err)
		}
		source.Facts = append(source.Facts, awscarry.StoredFact{
			SliceIndex:       int(ordinal.Int64) - 1,
			FactKind:         kind.String,
			StableFactKey:    stableKey.String,
			SchemaVersion:    schemaVersion.String,
			SourceConfidence: confidence.String,
			SourceSystem:     sourceSystem.String,
			SourceFactKey:    sourceFactKey.String,
			SourceURI:        sourceURI.String,
			SourceRecordID:   recID.String,
			ObservedAt:       observedAt.Time.UTC(),
			IsTombstone:      tombstone.Bool,
			Payload:          decoded,
		})
	}
	if err := rows.Err(); err != nil {
		return awscarry.Source{}, fmt.Errorf("iterate aws carry-forward source: %w", err)
	}
	return source, nil
}

// splitCarrySelectors separates standard payload-keyed selectors from active
// sole-loader fixed-service selectors. Fixed-service selectors without a
// matching sole-loader slice are omitted so ordinary carries never index-scan
// Trusted Advisor rows. All returned slices are non-nil so empty text[]
// parameters encode as "{}" rather than SQL NULL.
func splitCarrySelectors(
	selectors []awscarry.KindSelector, carrySlices []awscarry.Slice,
) (standardKinds, standardKeys, fixedKinds, fixedServices []string) {
	standardKinds = make([]string, 0, len(selectors))
	standardKeys = make([]string, 0, len(selectors))
	fixedKinds = make([]string, 0)
	fixedServices = make([]string, 0)
	for _, selector := range selectors {
		if selector.FixedService != "" {
			if hasSoleLoaderService(carrySlices, selector.FixedService) {
				fixedKinds = append(fixedKinds, selector.FactKind)
				fixedServices = append(fixedServices, selector.FixedService)
			}
			continue
		}
		if selector.ServiceKeyField != "" {
			standardKinds = append(standardKinds, selector.FactKind)
			standardKeys = append(standardKeys, selector.ServiceKeyField)
		}
	}
	return standardKinds, standardKeys, fixedKinds, fixedServices
}

func hasSoleLoaderService(carrySlices []awscarry.Slice, service string) bool {
	for _, slice := range carrySlices {
		if slice.SoleLoader && slice.ServiceKind == service {
			return true
		}
	}
	return false
}

// distinctSorted returns values without duplicates, sorted, so the reader's
// service prefilter checks each payload field once.
func distinctSorted(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

// decodePayload keeps numbers as json.Number so a carried payload re-encodes
// with the digits it was stored with.
func decodePayload(raw string) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// markerRecord is the JSON shape of one marker under the generation
// payload's aws_carry_forward key.
type markerRecord struct {
	ServiceKind        string `json:"service_kind"`
	Region             string `json:"region"`
	ErrorClass         string `json:"error_class"`
	SourceGenerationID string `json:"source_generation_id"`
	CarriedFacts       int    `json:"carried_facts"`
	OldestObservedAt   string `json:"oldest_observed_at"`
	// Effect is set only on a posture-cut marker.
	Effect string `json:"effect,omitempty"`
	// SoleLoader is set only on a slice carried under the #12482 sole-loader
	// rule.
	SoleLoader bool `json:"sole_loader,omitempty"`
}

// VerifySourceWriter returns the commit-transaction writer for verification.
// It records the markers on the new generation when the source is still the
// newest pending or active predecessor, and otherwise returns
// *awscarry.SourceChangedError so the committer rolls the generation back.
func (s *Store) VerifySourceWriter(verification awscarry.Verification) collector.GenerationStateWriter {
	return func(ctx context.Context, exec collector.CommitExecutor) error {
		records := make([]markerRecord, len(verification.Markers))
		for i, marker := range verification.Markers {
			records[i] = markerRecord{
				ServiceKind:        marker.ServiceKind,
				Region:             marker.Region,
				ErrorClass:         marker.ErrorClass,
				SourceGenerationID: marker.SourceGenerationID,
				CarriedFacts:       marker.CarriedFacts,
				OldestObservedAt:   marker.OldestObservedAt.UTC().Format(time.RFC3339Nano),
				Effect:             marker.Effect,
				SoleLoader:         marker.SoleLoader,
			}
		}
		encoded, err := json.Marshal(records)
		if err != nil {
			return fmt.Errorf("encode aws carry-forward markers: %w", err)
		}
		result, err := exec.ExecContext(ctx, verifySourceQuery,
			verification.ScopeID, verification.GenerationID, verification.SourceGenerationID, string(encoded))
		if err != nil {
			return fmt.Errorf("verify aws carry-forward source: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("verify aws carry-forward source: rows affected: %w", err)
		}
		if affected == 1 {
			return nil
		}
		s.recordSourceChanged(ctx, verification)
		return &awscarry.SourceChangedError{
			ScopeID:            verification.ScopeID,
			GenerationID:       verification.GenerationID,
			SourceGenerationID: verification.SourceGenerationID,
		}
	}
}

func (s *Store) recordSourceChanged(ctx context.Context, verification awscarry.Verification) {
	if s.Instruments != nil && s.Instruments.AWSCarryForwardSlices != nil {
		for _, marker := range verification.Markers {
			s.Instruments.AWSCarryForwardSlices.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrFailureClass(marker.ErrorClass),
				telemetry.AttrOutcome(awscarry.OutcomeSourceChanged),
			))
		}
	}
	if s.Logger == nil {
		return
	}
	s.Logger.WarnContext(ctx, "aws carry-forward source changed before commit; refusing generation for retry",
		slog.String(telemetry.LogKeyScopeID, verification.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, verification.GenerationID),
		slog.String("source_generation_id", verification.SourceGenerationID),
		slog.Int("slice_count", len(verification.Markers)),
		slog.String(telemetry.LogKeyFailureClass, awscarry.FailureClassSourceChanged))
}
