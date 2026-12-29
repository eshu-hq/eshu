// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsssm "github.com/eshu-hq/eshu/go/internal/ssmhost"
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

// DecodeApplication decodes one aws_ssm_host_application envelope through
// strict field reads.
func DecodeApplication(env facts.Envelope) (Application, error) {
	return factsssm.DecodeApplication(env)
}

// DecodePlatform decodes one aws_ssm_host_platform envelope through strict
// field reads with the same quarantine contract as DecodeApplication.
func DecodePlatform(env facts.Envelope) (Platform, error) {
	return factsssm.DecodePlatform(env)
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
func CanonicalApplicationRowHash(app Application) string {
	return factsssm.CanonicalApplicationRowHash(app)
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
