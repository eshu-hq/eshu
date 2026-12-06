// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfstate builds the Terraform-state-to-CloudResource APPLIED_AS
// materialization reducer intent from one immutable scope generation: when the
// generation carries any aws_resource or ec2_instance_posture fact, it enqueues
// DomainTerraformStateCloudMaterialization so the reducer joins active
// terraform_state_resource ARNs against committed CloudResource UIDs and maintains
// exact APPLIED_AS graph edges across retractions and retries.
package tfstate
