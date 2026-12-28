// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ifa wires the build-tagged Ifa fault-injection graph executor
// decorator and lease-expiry barrier for the reducer runtime.
//
// In default builds (!ifafaultinjection), BuildGraphWriteChain installs only
// the production graph write-backpressure gate and returns no-op fault and
// barrier wrappers without inspecting fault environment variables. Under
// -tags ifafaultinjection, ESHU_IFA_FAULT_SCRIPT and
// ESHU_IFA_LEASE_EXPIRY_BARRIER activate the scripted graph fault decorator
// and exact-claim lease-expiry rendezvous barrier.
package ifa
