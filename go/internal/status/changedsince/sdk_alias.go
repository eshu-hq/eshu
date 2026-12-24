// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package changedsince

import sdkchangedsince "github.com/eshu-hq/eshu-sdk/runtimecontract/status/changedsince"

// Category aliases sdkchangedsince.Category for core callers.
type Category = sdkchangedsince.Category

// CategoryDelta aliases sdkchangedsince.CategoryDelta for core callers.
type CategoryDelta = sdkchangedsince.CategoryDelta

// Classification aliases sdkchangedsince.Classification for core callers.
type Classification = sdkchangedsince.Classification

// Counts aliases sdkchangedsince.Counts for core callers.
type Counts = sdkchangedsince.Counts

// Filter aliases sdkchangedsince.Filter for core callers.
type Filter = sdkchangedsince.Filter

// Sample aliases sdkchangedsince.Sample for core callers.
type Sample = sdkchangedsince.Sample

// ServiceFilter aliases sdkchangedsince.ServiceFilter for core callers.
type ServiceFilter = sdkchangedsince.ServiceFilter

// ServiceSummary aliases sdkchangedsince.ServiceSummary for core callers.
type ServiceSummary = sdkchangedsince.ServiceSummary

// Summary aliases sdkchangedsince.Summary for core callers.
type Summary = sdkchangedsince.Summary

// UnavailableReason aliases sdkchangedsince.UnavailableReason for core callers.
type UnavailableReason = sdkchangedsince.UnavailableReason

// Constants aliasing sdkchangedsince for core callers.
const (
	Added                            = sdkchangedsince.Added
	CategoryContentEntities          = sdkchangedsince.CategoryContentEntities
	CategoryDependencies             = sdkchangedsince.CategoryDependencies
	CategoryDeployment               = sdkchangedsince.CategoryDeployment
	CategoryDocs                     = sdkchangedsince.CategoryDocs
	CategoryFacts                    = sdkchangedsince.CategoryFacts
	CategoryFiles                    = sdkchangedsince.CategoryFiles
	CategoryIncidents                = sdkchangedsince.CategoryIncidents
	CategoryOwnership                = sdkchangedsince.CategoryOwnership
	CategoryRuntime                  = sdkchangedsince.CategoryRuntime
	CategoryVulnerabilities          = sdkchangedsince.CategoryVulnerabilities
	DefaultSampleLimit               = sdkchangedsince.DefaultSampleLimit
	MaxSampleLimit                   = sdkchangedsince.MaxSampleLimit
	MaxSampleOffset                  = sdkchangedsince.MaxSampleOffset
	MaxServiceScopeCandidates        = sdkchangedsince.MaxServiceScopeCandidates
	Retired                          = sdkchangedsince.Retired
	Superseded                       = sdkchangedsince.Superseded
	UnavailableBaselineNotComparable = sdkchangedsince.UnavailableBaselineNotComparable
	UnavailableRetentionExpired      = sdkchangedsince.UnavailableRetentionExpired
	Unchanged                        = sdkchangedsince.Unchanged
	Updated                          = sdkchangedsince.Updated
)

// Variables and functions aliasing sdkchangedsince for core callers.
var (
	Categories        = sdkchangedsince.Categories
	Classifications   = sdkchangedsince.Classifications
	ServiceCategories = sdkchangedsince.ServiceCategories
	Timestamp         = sdkchangedsince.Timestamp
)
