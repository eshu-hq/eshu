// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

// CapabilitySupport records the truth ceiling and minimum profile for one capability.
type CapabilitySupport struct {
	LocalLightweightMax   *TruthLevel
	LocalAuthoritativeMax *TruthLevel
	LocalFullStackMax     *TruthLevel
	ProductionMax         *TruthLevel
	RequiredProfile       QueryProfile
}

// CapabilityRegistration binds a capability ID to its support contract.
type CapabilityRegistration struct {
	Capability string
	Support    CapabilitySupport
}

// HardcodedSecretCapability names the hardcoded-secret investigation capability.
const HardcodedSecretCapability = "security.hardcoded_secrets"
