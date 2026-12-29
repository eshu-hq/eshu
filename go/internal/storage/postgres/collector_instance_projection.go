// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// CollectorInstanceProjectionVersion aliases the pgshared derivation
// version (Wave 1A workflow/control extraction): the derivation lives in
// the leaf so the workflow control store and the status readers share one
// definition without importing each other.
const CollectorInstanceProjectionVersion = pgshared.CollectorInstanceProjectionVersion

type canonicalCollectorConfiguration = pgshared.CanonicalCollectorConfiguration

var deriveCollectorInstanceProjection = pgshared.DeriveCollectorInstanceProjection

var collectorInstanceConfigurationSHA256 = pgshared.CollectorInstanceConfigurationSHA256

var canonicalizeCollectorConfigurations = pgshared.CanonicalizeCollectorConfigurations
