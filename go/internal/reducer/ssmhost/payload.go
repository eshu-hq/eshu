// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	factsssm "github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const (
	ssmInventoryTypeApplication = "AWS:Application"

	ssmPlatformSourceInventory                   = "ssm_inventory"
	ssmPlatformSourceDescribeInstanceInformation = "describe_instance_information"

	ssmEC2ResourceType = "AWS::EC2::Instance"
)

// Application is one allowlisted AWS:Application inventory row for one EC2
// managed node in one dated capture.
type Application = factsssm.Application

// Platform is the platform observation for one EC2 managed node with its
// provenance.
type Platform = factsssm.Platform

// envelopeView converts a durable fact envelope into the narrow Layer-0
// view the contract decoders read.
func envelopeView(env facts.Envelope) factsssm.EnvelopeView {
	return factsssm.EnvelopeView{
		FactID:      env.FactID,
		FactKind:    env.FactKind,
		ObservedAt:  env.ObservedAt,
		Payload:     env.Payload,
		IsTombstone: env.IsTombstone,
	}
}

// DecodeApplication decodes one aws_ssm_host_application envelope through
// strict field reads.
func DecodeApplication(env facts.Envelope) (Application, error) {
	return factsssm.DecodeApplication(envelopeView(env))
}

// DecodePlatform decodes one aws_ssm_host_platform envelope through strict
// field reads.
func DecodePlatform(env facts.Envelope) (Platform, error) {
	return factsssm.DecodePlatform(envelopeView(env))
}

// ApplicationStableKey returns the stable key for one application observation.
func ApplicationStableKey(app Application) string {
	return factsssm.ApplicationStableKey(app)
}

// PlatformUID returns the graph uid for one host and platform provenance.
func PlatformUID(host cloud.SSMHostTuple, source string) string {
	return factsssm.PlatformUID(host, source)
}

// PlatformStableKey returns the stable key for one platform observation.
func PlatformStableKey(platform Platform) string {
	return factsssm.PlatformStableKey(platform)
}

// CanonicalApplicationRowHash returns the hex SHA-256 of the canonical
// allowlisted row.
var CanonicalApplicationRowHash = factsssm.CanonicalApplicationRowHash
