// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
)

func TestAWSDriftHandlerStoresWireOverSQLDB(t *testing.T) {
	t.Parallel()

	database := postgres.SQLDB{}
	var _ awscloud.AWSCloudRuntimeDriftEvidenceLoader = drift.PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: database}
	var _ awscloud.AWSCloudRuntimeDriftReadinessChecker = drift.PostgresAWSCloudRuntimeDriftReadinessChecker{DB: database}
	var _ awscloud.AWSCloudRuntimeDriftFencingTokenIssuer = drift.PostgresAWSCloudRuntimeDriftFencingTokenIssuer{DB: database}
	_ = drift.AWSCloudRuntimeDriftAdmissionBeginner{Beginner: database}
}
