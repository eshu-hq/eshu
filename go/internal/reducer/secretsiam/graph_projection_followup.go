// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import secretsiamcontract "github.com/eshu-hq/eshu/go/internal/contract/secrets/iam"

// GraphProjectionFollowUpWriter enqueues the secrets/IAM graph-projection
// follow-up intent after the trust-chain stage commits a generation's
// read-model facts.
type GraphProjectionFollowUpWriter = secretsiamcontract.GraphProjectionFollowUpWriter
