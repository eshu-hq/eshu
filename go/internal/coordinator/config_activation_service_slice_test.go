// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/coordinator/planner/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// awsSliceConfig builds a config block with one target_scopes entry per
// service list.
func awsSliceConfig(t *testing.T, serviceLists ...[]string) json.RawMessage {
	t.Helper()
	targets := make([]map[string]any, 0, len(serviceLists))
	for _, services := range serviceLists {
		targets = append(targets, map[string]any{
			"account_id":       "123456789012",
			"allowed_regions":  []string{"us-east-1"},
			"allowed_services": services,
		})
	}
	raw, err := json.Marshal(map[string]any{"target_scopes": targets})
	if err != nil {
		t.Fatalf("marshal component config: %v", err)
	}
	return raw
}

func validateAWSSliceActivation(t *testing.T, scopeID string, componentConfig json.RawMessage) error {
	t.Helper()
	host := &component.ActivationHostClaimMetadata{
		SourceSystem: "aws",
		Scope:        component.ActivationHostClaimScope{ID: scopeID, Kind: "region"},
	}
	return Config{
		DeploymentMode: deploymentModeActive,
		ClaimsEnabled:  true,
		CollectorInstances: []workflow.DesiredCollectorInstance{
			desiredActivationInstance(t, "aws-slice", scope.CollectorAWS, true, true, host, componentConfig),
		},
	}.Validate()
}

// TestConfigValidateRejectsDedicatedAWSSliceWithOtherServices proves a slice
// named after one service cannot collect another: the cloud security finding
// pass would treat the shard as that one service (eshu-hq/eshu#12543).
func TestConfigValidateRejectsDedicatedAWSSliceWithOtherServices(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name        string
		slice       string
		services    [][]string
		wantService string
		wantForeign []string
	}{
		{
			name:  "own service plus another finding service",
			slice: "guardduty", services: [][]string{{"guardduty", "inspector2"}},
			wantService: "guardduty", wantForeign: []string{"inspector2"},
		},
		{
			name:  "another service only",
			slice: "guardduty", services: [][]string{{"inspector2"}},
			wantService: "guardduty", wantForeign: []string{"inspector2"},
		},
		{
			name:  "non-finding service beside securityhub",
			slice: "securityhub", services: [][]string{{"securityhub", "ecr"}},
			wantService: "securityhub", wantForeign: []string{"ecr"},
		},
		{
			name:  "inspector2 slice",
			slice: "inspector2", services: [][]string{{"inspector2", "securityhub", "guardduty"}},
			wantService: "inspector2", wantForeign: []string{"guardduty", "securityhub"},
		},
		{
			name:  "trustedadvisor slice",
			slice: "trustedadvisor", services: [][]string{{"trustedadvisor", "inspector2"}},
			wantService: "trustedadvisor", wantForeign: []string{"inspector2"},
		},
		{
			name:  "a later target scope adds the other service",
			slice: "config", services: [][]string{{"config"}, {"config", "GuardDuty"}},
			wantService: "config", wantForeign: []string{"guardduty"},
		},
		{
			name:  "alias slice names the canonical service",
			slice: "org", services: [][]string{{"organizations", "ec2"}},
			wantService: "organizations", wantForeign: []string{"ec2"},
		},
		{
			name:  "health slice",
			slice: "health", services: [][]string{{"health", "guardduty"}},
			wantService: "health", wantForeign: []string{"guardduty"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scopeID := "aws:123456789012:us-east-1:" + tt.slice
			err := validateAWSSliceActivation(t, scopeID, awsSliceConfig(t, tt.services...))
			var sliceErr *freshness.ServiceSliceError
			if !errors.As(err, &sliceErr) {
				t.Fatalf("Validate() error = %v, want *freshness.ServiceSliceError", err)
			}
			if sliceErr.Slice != tt.slice || sliceErr.Service != tt.wantService || !slices.Equal(sliceErr.Foreign, tt.wantForeign) {
				t.Fatalf("error = %+v, want slice %q service %q foreign %v", sliceErr, tt.slice, tt.wantService, tt.wantForeign)
			}
			for _, want := range append([]string{"aws-slice", scopeID, "allowed_services"}, tt.wantForeign...) {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Validate() error = %q, want it to name %q", err, want)
				}
			}
		})
	}
}

// TestConfigValidateAcceptsUnambiguousAWSSlices pairs the rejections: a slice
// that only collects its own service, a multi-service label, a regional scope,
// and a non-dedicated slice with no readable services all pass.
func TestConfigValidateAcceptsUnambiguousAWSSlices(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name            string
		scopeID         string
		componentConfig json.RawMessage
	}{
		{
			name:            "dedicated slice with its own service",
			scopeID:         "aws:123456789012:us-east-1:guardduty",
			componentConfig: awsSliceConfig(t, []string{"guardduty"}),
		},
		{
			name:            "inspector alias slice with inspector2",
			scopeID:         "aws:123456789012:us-east-1:inspector",
			componentConfig: awsSliceConfig(t, []string{"inspector2"}),
		},
		{
			name:            "multi-service label",
			scopeID:         "aws:123456789012:us-east-1:core",
			componentConfig: awsSliceConfig(t, []string{"guardduty", "inspector2", "ec2"}),
		},
		{
			name:            "service slice the finding pass does not dedicate",
			scopeID:         "aws:123456789012:us-east-1:ecr",
			componentConfig: awsSliceConfig(t, []string{"ecr", "inspector2"}),
		},
		{
			name:            "regional scope",
			scopeID:         "aws:123456789012:us-east-1",
			componentConfig: awsSliceConfig(t, []string{"guardduty", "inspector2"}),
		},
		{
			name:    "multi-service slice with no config block",
			scopeID: "aws:123456789012:us-east-1:core",
		},
		{
			name:            "non-dedicated slice with rejected target_scopes",
			scopeID:         "aws:123456789012:us-east-1:ecr",
			componentConfig: json.RawMessage(`{"target_scopes":[]}`),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := validateAWSSliceActivation(t, tt.scopeID, tt.componentConfig); err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

// TestConfigValidateRejectsUnverifiableDedicatedAWSSlice proves a dedicated
// slice cannot pass startup validation when its services cannot be read.
func TestConfigValidateRejectsUnverifiableDedicatedAWSSlice(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name            string
		componentConfig json.RawMessage
	}{
		{name: "no config block"},
		{name: "empty target_scopes", componentConfig: json.RawMessage(`{"target_scopes":[]}`)},
		{name: "no allowed_services", componentConfig: json.RawMessage(`{"target_scopes":[{"account_id":"123456789012","allowed_regions":["us-east-1"]}]}`)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scopeID := "aws:123456789012:us-east-1:guardduty"
			err := validateAWSSliceActivation(t, scopeID, tt.componentConfig)
			if !errors.Is(err, freshness.ErrInvalidComponentTargetScopes) {
				t.Fatalf("Validate() error = %v, want ErrInvalidComponentTargetScopes", err)
			}
			for _, want := range []string{"aws-slice", scopeID, "allowed_services"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Validate() error = %q, want it to name %q", err, want)
				}
			}
		})
	}
}
