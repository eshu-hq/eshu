// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer"
)

type ec2BlockDeviceKMSPostureReadinessQueueDB struct {
	now               time.Time
	instanceNodeReady bool
	resourceNodeReady bool
}

func (database *ec2BlockDeviceKMSPostureReadinessQueueDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (database *ec2BlockDeviceKMSPostureReadinessQueueDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "FROM fact_work_items") || !strings.Contains(query, "FROM claimed") {
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
	if !strings.Contains(query, "ec2_block_device_kms_posture_materialization") {
		return nil, fmt.Errorf("claim query missing ec2 block-device KMS posture readiness gate:\n%s", query)
	}

	// The dual scope-prefix requirements live in the requirements list
	// the readiness triggers consume; the claim enrolls the collapsed
	// ec2_scope_prefix gate class (#11941, #12918).
	if !queryHasBoundedReadinessRequirement(query, string(reducer.DomainEC2BlockDeviceKMSPostureMaterialization), "ec2_scope_prefix", "canonical_nodes_committed") {
		return nil, fmt.Errorf("claim query missing ec2 scope-prefix readiness enrollment:\n%s", query)
	}
	gatesInstanceNode := queryHasScopePrefixReadinessRequirement(
		reducerClaimReadinessRequirementsCTE(),
		string(reducer.DomainEC2BlockDeviceKMSPostureMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
		"ec2_instance_node_materialization:",
	)
	gatesResourceNode := queryHasScopePrefixReadinessRequirement(
		reducerClaimReadinessRequirementsCTE(),
		string(reducer.DomainEC2BlockDeviceKMSPostureMaterialization),
		"cloud_resource_uid",
		"canonical_nodes_committed",
		"aws_resource_materialization:",
	)
	if !gatesInstanceNode {
		return nil, fmt.Errorf("claim query missing the EC2 instance node phase requirement:\n%s", query)
	}
	if !gatesResourceNode {
		return nil, fmt.Errorf("claim query missing the EBS/KMS resource node phase requirement:\n%s", query)
	}
	if !database.instanceNodeReady || !database.resourceNodeReady {
		return &queueFakeRows{}, nil
	}

	return &queueFakeRows{rows: [][]any{{
		"reducer-ec2-block-device-kms-1",
		"aws:111122223333:us-east-1:ec2",
		"gen-aws-1",
		string(reducer.DomainEC2BlockDeviceKMSPostureMaterialization),
		1,
		int64(0),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		database.now.Add(-time.Minute),
		[]byte(`{"entity_key":"ec2_block_device_kms_posture_materialization:aws:111122223333:us-east-1:ec2","reason":"ec2 block-device posture observed","fact_id":"fact-posture-1","source_system":"aws"}`),
	}}}, nil
}

func TestReducerQueueClaimWaitsForEC2BlockDeviceKMSPostureDualReadinessBehavior(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 11, 10, 0, 0, time.UTC)
	cases := []struct {
		name              string
		instanceNodeReady bool
		resourceNodeReady bool
		wantClaimed       bool
	}{
		{name: "neither phase committed", instanceNodeReady: false, resourceNodeReady: false, wantClaimed: false},
		{name: "only instance node phase committed", instanceNodeReady: true, resourceNodeReady: false, wantClaimed: false},
		{name: "only resource node phase committed", instanceNodeReady: false, resourceNodeReady: true, wantClaimed: false},
		{name: "both phases committed", instanceNodeReady: true, resourceNodeReady: true, wantClaimed: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &ec2BlockDeviceKMSPostureReadinessQueueDB{
				now:               now,
				instanceNodeReady: tc.instanceNodeReady,
				resourceNodeReady: tc.resourceNodeReady,
			}
			queue := reducerqueue.NewReducerQueue(database, "test-owner", time.Minute)
			queue.Now = func() time.Time { return now }

			intent, claimed, err := queue.Claim(context.Background())
			if err != nil {
				t.Fatalf("Claim() error = %v", err)
			}
			if claimed != tc.wantClaimed {
				t.Fatalf("Claim() claimed = %v, want %v", claimed, tc.wantClaimed)
			}
			if !tc.wantClaimed {
				return
			}
			if got, want := intent.Domain, reducer.DomainEC2BlockDeviceKMSPostureMaterialization; got != want {
				t.Fatalf("claimed domain = %q, want %q", got, want)
			}
		})
	}
}

func TestReducerConflictBlockageReportsEC2BlockDeviceKMSPostureReadiness(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"ec2_block_device_kms_posture_materialization",
		"ec2_instance_node_materialization:",
		"aws_resource_materialization:",
	} {
		if !strings.Contains(reducerConflictBlockageQuery, want) {
			t.Fatalf("blockage query missing EC2 block-device KMS posture readiness token %q:\n%s", want, reducerConflictBlockageQuery)
		}
	}
}
