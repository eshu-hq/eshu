// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import tfbackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"

// CommitAnchor aliases tfstate/backend.CommitAnchor.
type CommitAnchor = tfbackend.CommitAnchor

// TerraformBackendRow aliases tfstate/backend.TerraformBackendRow.
type TerraformBackendRow = tfbackend.TerraformBackendRow

// TerraformBackendQuery aliases tfstate/backend.TerraformBackendQuery.
type TerraformBackendQuery = tfbackend.TerraformBackendQuery

// BackendLocatorKey aliases tfstate/backend.BackendLocatorKey.
type BackendLocatorKey = tfbackend.BackendLocatorKey

// BatchTerraformBackendQuery aliases tfstate/backend.BatchTerraformBackendQuery.
type BatchTerraformBackendQuery = tfbackend.BatchTerraformBackendQuery

// BackendCommitResolution aliases tfstate/backend.BackendCommitResolution.
type BackendCommitResolution = tfbackend.BackendCommitResolution

// Resolver aliases tfstate/backend.Resolver.
type Resolver = tfbackend.Resolver

// NewResolver aliases tfstate/backend.NewResolver.
var NewResolver = tfbackend.NewResolver

// ErrNoConfigRepoOwnsBackend aliases tfstate/backend.ErrNoConfigRepoOwnsBackend.
var ErrNoConfigRepoOwnsBackend = tfbackend.ErrNoConfigRepoOwnsBackend

// ErrAmbiguousBackendOwner aliases tfstate/backend.ErrAmbiguousBackendOwner.
var ErrAmbiguousBackendOwner = tfbackend.ErrAmbiguousBackendOwner

// AmbiguousBackendOwnerError aliases tfstate/backend.AmbiguousBackendOwnerError.
type AmbiguousBackendOwnerError = tfbackend.AmbiguousBackendOwnerError
