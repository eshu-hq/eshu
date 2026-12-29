// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloud owns AWS, Azure, and GCP cloud resource and relationship
// materialization, cloud resource node retraction, infrastructure platform
// extraction and materialization, and projected-source edge backfilling.
//
// Handlers in this package read committed cloud facts through factload,
// decode payloads through schemadecode and factdecode, write canonical
// CloudResource and Platform nodes and relationships through narrow graph
// writer ports, and publish graph-projection readiness milestones through
// gpphase. This package does not import the root reducer package.
package cloud
