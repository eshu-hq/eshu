// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
)

func TestPartitionFailure(t *testing.T) {
	t.Parallel()

	inputErr := NewFactDecodeError("aws_ssm_host_application", &factschema.DecodeError{
		FactKind:       "aws_ssm_host_application",
		Classification: factschema.ClassificationInputInvalid,
		Field:          "instance_id",
		Err:            errors.New("missing"),
	})
	q, ok, fatal := PartitionFailure("fact-1", "aws_ssm_host_application", inputErr)
	if fatal != nil || !ok || q.FactID != "fact-1" || q.Field != "instance_id" {
		t.Fatalf("PartitionFailure(input_invalid) = (%+v, %t, %v), want quarantined", q, ok, fatal)
	}

	majorErr := NewFactDecodeError("aws_ssm_host_application", &factschema.DecodeError{
		FactKind:       "aws_ssm_host_application",
		Classification: factschema.ClassificationInputInvalid,
		Field:          "schema_version",
		Err:            fmt.Errorf("%w: 2.0.0", factschema.ErrUnsupportedSchemaMajor),
	})
	_, ok, fatal = PartitionFailure("fact-2", "aws_ssm_host_application", majorErr)
	if ok || fatal == nil {
		t.Fatalf("PartitionFailure(unsupported_major) = (ok=%t, fatal=%v), want fatal", ok, fatal)
	}
}
