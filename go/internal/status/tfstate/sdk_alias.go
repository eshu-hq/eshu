// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import sdktfstate "github.com/eshu-hq/eshu-sdk/runtimecontract/status/tfstate"

// LocatorSerial aliases sdktfstate.LocatorSerial for core callers.
type LocatorSerial = sdktfstate.LocatorSerial

// LocatorWarning aliases sdktfstate.LocatorWarning for core callers.
type LocatorWarning = sdktfstate.LocatorWarning

// Report aliases sdktfstate.Report for core callers.
type Report = sdktfstate.Report

// ReportJSON aliases sdktfstate.ReportJSON for core callers.
type ReportJSON = sdktfstate.ReportJSON

// SerialJSON aliases sdktfstate.SerialJSON for core callers.
type SerialJSON = sdktfstate.SerialJSON

// WarningJSON aliases sdktfstate.WarningJSON for core callers.
type WarningJSON = sdktfstate.WarningJSON

// WarningSummary aliases sdktfstate.WarningSummary for core callers.
type WarningSummary = sdktfstate.WarningSummary

// WarningSummaryJSON aliases sdktfstate.WarningSummaryJSON for core callers.
type WarningSummaryJSON = sdktfstate.WarningSummaryJSON

// Constants aliasing sdktfstate for core callers.
const (
	MaxRecentWarnings      = sdktfstate.MaxRecentWarnings
	MaxRecentWarningsTotal = sdktfstate.MaxRecentWarningsTotal
)

// Variables and functions aliasing sdktfstate for core callers.
var (
	BoundRecentWarnings = sdktfstate.BoundRecentWarnings
	CloneSerials        = sdktfstate.CloneSerials
	CloneWarnings       = sdktfstate.CloneWarnings
	GroupWarningsByKind = sdktfstate.GroupWarningsByKind
	ReportJSONFrom      = sdktfstate.ReportJSONFrom
	SortSerials         = sdktfstate.SortSerials
	SortWarnings        = sdktfstate.SortWarnings
	SummarizeWarnings   = sdktfstate.SummarizeWarnings
)
