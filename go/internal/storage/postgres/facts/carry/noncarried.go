// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	awscarry "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CountNonCarriedPriorFactsQuery counts, for one prior (scope_id, generation_id),
// the rows belonging to transiently loader-failed non-carried AWS services and
// the prior generation's aws_warning rows (#12590). It runs only when the
// destructive-successor guard's raw collector ratio would otherwise refuse a
// full AWS successor that recorded a non-carried loader failure.
//
// $3 is the deduplicated union of 'aws_warning' and every failed non-carried
// fact_kind, so fact_records_scope_generation_idx (scope_id, generation_id,
// fact_kind, observed_at DESC) bounds the read strictly to those kinds.
// $4/$5 pair each regional failed (fact_kind, region); $6 lists account-global
// failed fact kinds whose payload region is the flagged resource's region or
// null (trustedadvisor).
const CountNonCarriedPriorFactsQuery = `
SELECT
    COUNT(*) FILTER (
        WHERE fact.fact_kind = ANY($6::text[])
           OR EXISTS (
               SELECT 1
               FROM unnest($4::text[], $5::text[]) AS target(fact_kind, region)
               WHERE target.fact_kind = fact.fact_kind
                 AND fact.payload ->> 'region' = target.region
           )
    ),
    COUNT(*) FILTER (WHERE fact.fact_kind = 'aws_warning')
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = ANY($3::text[])
`

// NonCarriedPriorCounts holds the prior generation counts returned by
// CountNonCarriedPriorFactsQuery.
type NonCarriedPriorCounts struct {
	Excluded int
	Warnings int
}

// CountNonCarriedPriorFacts runs CountNonCarriedPriorFactsQuery on queryer
// (the commit transaction, keeping a probing commit to one connection).
func CountNonCarriedPriorFacts(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	generationID string,
	failed []awscarry.NonCarriedSlice,
) (NonCarriedPriorCounts, error) {
	if queryer == nil {
		return NonCarriedPriorCounts{}, errors.New("count non-carried prior facts: nil queryer")
	}
	if scopeID == "" || generationID == "" {
		return NonCarriedPriorCounts{}, errors.New("count non-carried prior facts: scope and generation ids are required")
	}
	if len(failed) == 0 {
		return NonCarriedPriorCounts{}, nil
	}
	allKinds, regionalKinds, regionalRegions, globalKinds := nonCarriedQueryArgs(failed)
	rows, err := queryer.QueryContext(ctx, CountNonCarriedPriorFactsQuery,
		scopeID, generationID,
		array.StringArray(allKinds),
		array.StringArray(regionalKinds),
		array.StringArray(regionalRegions),
		array.StringArray(globalKinds),
	)
	if err != nil {
		return NonCarriedPriorCounts{}, fmt.Errorf("query non-carried prior facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var counts NonCarriedPriorCounts
	if rows.Next() {
		if err := rows.Scan(&counts.Excluded, &counts.Warnings); err != nil {
			return NonCarriedPriorCounts{}, fmt.Errorf("scan non-carried prior facts: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return NonCarriedPriorCounts{}, fmt.Errorf("iterate non-carried prior facts: %w", err)
	}
	return counts, nil
}

// nonCarriedQueryArgs builds the deterministic non-nil text[] arguments for
// CountNonCarriedPriorFactsQuery. Every array is non-nil so empty arms encode
// as '{}' rather than SQL NULL.
func nonCarriedQueryArgs(failed []awscarry.NonCarriedSlice) (allKinds, regionalKinds, regionalRegions, globalKinds []string) {
	kindSet := []string{cloud.AWSWarningFactKind}
	regionalKinds = []string{}
	regionalRegions = []string{}
	globalSet := []string{}
	for _, slice := range failed {
		for _, kind := range slice.FactKinds {
			kindSet = append(kindSet, kind)
			if slice.Regional {
				regionalKinds = append(regionalKinds, kind)
				regionalRegions = append(regionalRegions, slice.Region)
			} else {
				globalSet = append(globalSet, kind)
			}
		}
	}
	allKinds = distinctSorted(kindSet)
	globalKinds = distinctSorted(globalSet)
	if globalKinds == nil {
		globalKinds = []string{}
	}
	return allKinds, regionalKinds, regionalRegions, globalKinds
}

// NonCarriedGuardSide is one sized prior generation evaluated by
// EvaluateNonCarriedGuard.
type NonCarriedGuardSide struct {
	GenerationID string
	Collector    int
}

// NonCarriedGuardOutcome is the probed destructive-successor verdict and the
// structured counts logged on the successor_guard stage.
type NonCarriedGuardOutcome struct {
	Refuse            bool
	FailedServices    string
	PriorExcluded     int
	PriorWarnings     int
	SuccessorWarnings int
	AdjustedPrior     int
	AdjustedSuccessor int
	ProbeDuration     time.Duration
}

// LogAttrs returns the structured slog attributes for the successor_guard log.
func (o NonCarriedGuardOutcome) LogAttrs() []any {
	return []any{
		slog.String("non_carried_failed_services", o.FailedServices),
		slog.Int("prior_non_carried_excluded_fact_count", o.PriorExcluded),
		slog.Int("prior_warning_fact_count", o.PriorWarnings),
		slog.Int("successor_warning_fact_count", o.SuccessorWarnings),
		slog.Int("adjusted_prior_fact_count", o.AdjustedPrior),
		slog.Int("adjusted_successor_fact_count", o.AdjustedSuccessor),
		slog.Float64("non_carried_probe_duration_seconds", o.ProbeDuration.Seconds()),
	}
}

// EvaluateNonCarriedGuard probes the deciding prior side (and, when a pending
// candidate and an active generation are both sized, the other side too if its
// raw collector count would have refused) and finishes with
// backfill.DecideNonCarriedLoaderFailure. Either side refusing refuses the
// commit, preserving the #8750 F1 invariant that a pending candidate cannot
// weaken the guard against the active generation. Any query failure fails
// closed.
func EvaluateNonCarriedGuard(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	primary NonCarriedGuardSide,
	secondary *NonCarriedGuardSide,
	successorFacts int,
	observer awscarry.NonCarriedObserver,
) (NonCarriedGuardOutcome, error) {
	var failed []awscarry.NonCarriedSlice
	var successorWarnings int
	if observer != nil {
		failed = observer.FailedSlices()
		successorWarnings = observer.WarningCount()
	}
	services := failedServiceList(failed)

	start := time.Now()
	counts, err := CountNonCarriedPriorFacts(ctx, queryer, scopeID, primary.GenerationID, failed)
	if err != nil {
		return NonCarriedGuardOutcome{}, err
	}
	refuse, adjPrior, adjSuccessor := backfill.DecideNonCarriedLoaderFailure(
		primary.Collector, counts.Excluded, counts.Warnings, successorFacts, successorWarnings,
	)
	outcome := NonCarriedGuardOutcome{
		Refuse:            refuse,
		FailedServices:    services,
		PriorExcluded:     counts.Excluded,
		PriorWarnings:     counts.Warnings,
		SuccessorWarnings: successorWarnings,
		AdjustedPrior:     adjPrior,
		AdjustedSuccessor: adjSuccessor,
		ProbeDuration:     time.Since(start),
	}
	if refuse || secondary == nil || secondary.GenerationID == "" || secondary.GenerationID == primary.GenerationID {
		return outcome, nil
	}
	secRawRefuse, _ := backfill.RefuseDestructiveSuccessor(true, secondary.Collector, successorFacts, false)
	if !secRawRefuse {
		return outcome, nil
	}
	secCounts, err := CountNonCarriedPriorFacts(ctx, queryer, scopeID, secondary.GenerationID, failed)
	if err != nil {
		return NonCarriedGuardOutcome{}, err
	}
	secRefuse, secAdjPrior, secAdjSuccessor := backfill.DecideNonCarriedLoaderFailure(
		secondary.Collector, secCounts.Excluded, secCounts.Warnings, successorFacts, successorWarnings,
	)
	outcome.ProbeDuration = time.Since(start)
	if secRefuse {
		outcome.Refuse = true
		outcome.PriorExcluded = secCounts.Excluded
		outcome.PriorWarnings = secCounts.Warnings
		outcome.AdjustedPrior = secAdjPrior
		outcome.AdjustedSuccessor = secAdjSuccessor
	}
	return outcome, nil
}

func failedServiceList(failed []awscarry.NonCarriedSlice) string {
	names := make([]string, 0, len(failed))
	for _, slice := range failed {
		names = append(names, slice.ServiceKind)
	}
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ",")
}
