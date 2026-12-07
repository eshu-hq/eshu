// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package lateral owns the AWS VPC lateral reachability graph writer
// (VPCLateralReachabilityWriter), projecting (:CloudResource)-[:CAN_REACH_LATERALLY]->(:CloudResource)
// edges across same-VPC security groups, VPC peering connections, Transit
// Gateways, and VPC endpoints without fabricating missing nodes.
package lateral
