// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package runtimebind registers the CloudTrail metadata scanner and the
// dual-opt-in bounded finding-anchored CloudTrail activity enricher with the
// awsruntime registry.
//
// The package has no exported surface. Importing it for its init side effect
// adds the CloudTrail scanner builder, the ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED
// environment parser, and the CloudTrailActivityEnricher builder to awsruntime
// so DefaultScannerFactory and ClaimedSource resolve them without a central
// switch. Production callers pull every service binding through
// internal/collector/awscloud/awsruntime/bindings.
package runtimebind
