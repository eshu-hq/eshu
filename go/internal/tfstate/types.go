// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"fmt"
	"strings"
)

// BackendKind identifies the Terraform state backend family.
type BackendKind string

const (
	// BackendLocal identifies an exact operator-approved local state file.
	BackendLocal BackendKind = "local"
	// BackendS3 identifies an exact S3 object state backend.
	BackendS3 BackendKind = "s3"
	// BackendTerragrunt identifies a Terragrunt source that resolves to
	// another backend.
	BackendTerragrunt BackendKind = "terragrunt"
)

// StateKey identifies one exact state snapshot source.
type StateKey struct {
	BackendKind BackendKind
	Locator     string
	VersionID   string
}

// Validate checks the durable identity for a Terraform state source.
func (k StateKey) Validate() error {
	switch k.BackendKind {
	case BackendLocal, BackendS3, BackendTerragrunt:
	default:
		return fmt.Errorf("unsupported terraform state backend kind %q", k.BackendKind)
	}
	if strings.TrimSpace(k.Locator) == "" {
		return fmt.Errorf("terraform state source locator must not be blank")
	}
	return nil
}
