// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package selection

import sdkselection "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/selection"

// Aggregate aliases sdkselection.Aggregate for core callers.
type Aggregate = sdkselection.Aggregate

// Observation aliases sdkselection.Observation for core callers.
type Observation = sdkselection.Observation

// PageSelections aliases sdkselection.PageSelections for core callers.
type PageSelections = sdkselection.PageSelections

// State aliases sdkselection.State for core callers.
type State = sdkselection.State

// Summary aliases sdkselection.Summary for core callers.
type Summary = sdkselection.Summary

// UpstreamClassification aliases sdkselection.UpstreamClassification for core callers.
type UpstreamClassification = sdkselection.UpstreamClassification

// Constants aliasing sdkselection for core callers.
const (
	AggregateExcludedStillIngested = sdkselection.AggregateExcludedStillIngested
	AggregateNotSelected           = sdkselection.AggregateNotSelected
	AggregatePendingConfirmation   = sdkselection.AggregatePendingConfirmation
	AggregateSelected              = sdkselection.AggregateSelected
	AggregateUnknown               = sdkselection.AggregateUnknown
	ConfirmationMinSpan            = sdkselection.ConfirmationMinSpan
	StateArchivedExcluded          = sdkselection.StateArchivedExcluded
	StateNotListed                 = sdkselection.StateNotListed
	StateRuleExcluded              = sdkselection.StateRuleExcluded
	StateSelected                  = sdkselection.StateSelected
	UpstreamNotFoundOrInaccessible = sdkselection.UpstreamNotFoundOrInaccessible
	UpstreamRenamed                = sdkselection.UpstreamRenamed
	UpstreamStillPresent           = sdkselection.UpstreamStillPresent
	UpstreamTransferred            = sdkselection.UpstreamTransferred
)

// Variables and functions aliasing sdkselection for core callers.
var (
	Confirmed     = sdkselection.Confirmed
	Live          = sdkselection.Live
	Summarize     = sdkselection.Summarize
	SummarizePage = sdkselection.SummarizePage
)
