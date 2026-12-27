// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfig

import (
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu-sdk/terraformschema"
)

// Resource is the identity-relevant view of one resource block.
type Resource struct {
	// Type is the resource type label, such as "aws_s3_bucket".
	Type string
	// Name is the resource name label.
	Name string
	// ProviderLocalName is the local name from the provider meta-argument
	// ("aws" for provider = aws.west), or "" when the provider is implied.
	ProviderLocalName string
	// Literals maps an attribute path to its literal string value. Paths are
	// top-level attribute names and "metadata.<name>" for the nested metadata
	// block. Interpolated, computed, and non-string values are absent. Nil when
	// the block has no literal string attribute.
	Literals map[string]string
}

// ProviderRequirement is one required_providers entry.
type ProviderRequirement struct {
	// Source is the provider source address as written, or "" when absent.
	Source string
	// Version is the version constraint as written, or "" when absent.
	Version string
}

// File is the identity-relevant view of one configuration file.
type File struct {
	// Resources lists the file's resource blocks in source order.
	Resources []Resource
	// RequiredProviders maps a provider local name to its requirement, from
	// the file's own terraform { required_providers } blocks. Nil when empty.
	RequiredProviders map[string]ProviderRequirement
	// LockVersions maps a provider source address, as written in a lock file,
	// to its exact locked version. Nil when empty.
	LockVersions map[string]string
}

// MajorFrom names the input a Pin's major version came from.
type MajorFrom string

const (
	// MajorFromLock means the major came from an exact locked version.
	MajorFromLock MajorFrom = "lock"
	// MajorFromConstraint means the major came from a single-major
	// required_providers version constraint.
	MajorFromConstraint MajorFrom = "constraint"
	// MajorFromNone means nothing pinned a single major; Major is 0, which
	// asks the schema registry for a union over every bundled major.
	MajorFromNone MajorFrom = "none"
)

// Pin is the provider source and major version a resource resolves against.
type Pin struct {
	// Source is the required_providers source for the resource's local name,
	// or the local name itself (Terraform's implied provider) when absent.
	Source string
	// Major is the provider major version, or 0 for a union lookup.
	Major int
	// MajorFrom records which input set Major.
	MajorFrom MajorFrom
}

// PinFor returns the provider pin for res. The local name is the provider
// meta-argument's, else the resource type's prefix. The major comes from an
// exact locked version first, then a single-major version constraint, and is
// 0 otherwise.
func (f File) PinFor(res Resource) Pin {
	local := res.ProviderLocalName
	if local == "" {
		local, _, _ = strings.Cut(res.Type, "_")
	}
	req := f.RequiredProviders[local]
	pin := Pin{Source: strings.TrimSpace(req.Source), MajorFrom: MajorFromNone}
	if pin.Source == "" {
		pin.Source = local
	}
	if version, ok := f.lockVersion(pin.Source); ok {
		if major, ok := terraformschema.ParseMajorVersion(version); ok {
			pin.Major, pin.MajorFrom = major, MajorFromLock
			return pin
		}
	}
	if major, ok := terraformschema.ParseMajorVersion(req.Version); ok {
		pin.Major, pin.MajorFrom = major, MajorFromConstraint
	}
	return pin
}

// lockVersion finds the locked version whose source canonicalizes to the same
// provider as source. Registry hosts are compared through their canonical
// keys, so a registry.opentofu.org lock entry pins a hashicorp/aws source.
// Entries are scanned in sorted order so two hosts locking one provider
// resolve the same way on every run.
func (f File) lockVersion(source string) (string, bool) {
	if len(f.LockVersions) == 0 {
		return "", false
	}
	want, err := terraformschema.NormalizeProviderSource(source)
	if err != nil {
		return "", false
	}
	for _, lockSource := range slices.Sorted(maps.Keys(f.LockVersions)) {
		if got, err := terraformschema.NormalizeProviderSource(lockSource); err == nil && got == want {
			return strings.TrimSpace(f.LockVersions[lockSource]), true
		}
	}
	return "", false
}
