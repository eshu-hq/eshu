// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package freshness is a documentation-only namespace for the cloud
// freshness trigger contracts core packages still import after the
// coordinator namespace retired (Wave 2 pure-Go core excision).
//
// The aws child carries the AWS EventBridge freshness trigger types and
// delta planning used by webhook intake and the freshness stores. The gcp
// child carries the shared GCP scope vocabulary, and gcp/freshness carries
// the GCP Pub/Sub freshness trigger types and delta planning. These
// packages produce workflow rows and trigger documents only; they open no
// provider connections.
package freshness
