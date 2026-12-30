// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"
)

// SSMHostTuple is the EC2 managed-node observation boundary one SSM host
// inventory assessment covers. It aliases the Layer-0 assessment tuple in
// go/internal/contract/aws/ssmhost, which owns the stream-assessment logic.
type SSMHostTuple = ssmhost.HostTuple

// SSMHostApplicationViewRow is one admitted aws_ssm_host_application
// observation reduced to the assessment inputs.
type SSMHostApplicationViewRow = ssmhost.ApplicationViewRow

// SSMHostPlatformViewRow is one admitted aws_ssm_host_platform observation
// reduced to the assessment inputs.
type SSMHostPlatformViewRow = ssmhost.PlatformViewRow

// SSMHostStreamAssessment is the verdict for one host and inventory type.
type SSMHostStreamAssessment = ssmhost.StreamAssessment

// AssessSSMHostApplicationStream verdicts one host's application observations
// against the stale-age bound at read time.
var AssessSSMHostApplicationStream = ssmhost.AssessApplicationStream

// AssessSSMHostPlatformStream verdicts one host's platform observations at
// read time.
var AssessSSMHostPlatformStream = ssmhost.AssessPlatformStream

// SSMSkewPairs reports whether the application capture time and the platform
// evidence time admitted as one host view sit within the cross-type skew bound.
var SSMSkewPairs = ssmhost.SkewPairs
