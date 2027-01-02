// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
)

func TestAWSDriftHandlerStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	var _ cloud.AWSCloudRuntimeDriftEvidenceLoader = drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: database}
	var _ cloud.AWSCloudRuntimeDriftReadinessChecker = drift.PostgresAWSCloudRuntimeDriftReadinessChecker{DB: database}
	var _ cloud.AWSCloudRuntimeDriftFencingTokenIssuer = drift.PostgresAWSCloudRuntimeDriftFencingTokenIssuer{DB: database}
	_ = drift.AWSCloudRuntimeDriftAdmissionBeginner{Beginner: database}
}

func TestAWSCloudRuntimeDriftWriterForNilDBReturnsNil(t *testing.T) {
	t.Parallel()

	if writer := awsCloudRuntimeDriftWriterFor(nil); writer != nil {
		t.Fatalf("awsCloudRuntimeDriftWriterFor(nil) = %#v, want nil", writer)
	}
}
