// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/coordinator/component/activation"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func activationConfigJSONForTest(t *testing.T, componentID string, host *component.ActivationHostClaimMetadata, componentConfig json.RawMessage) string {
	t.Helper()
	cfg := activation.Config{
		SchemaVersion:    activation.ConfigSchema,
		ComponentID:      componentID,
		ComponentVersion: "0.1.0",
		Publisher:        "eshu-hq",
		ManifestDigest:   "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ConfigHandle:     "handle-test-1",
		Host:             host,
		Runtime: activation.RuntimeConfig{
			SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
			Adapter:     component.RuntimeAdapterOCI,
		},
		ComponentConfig: componentConfig,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal activation config: %v", err)
	}
	return string(raw)
}

func desiredActivationInstance(
	t *testing.T,
	instanceID string,
	kind scope.CollectorKind,
	enabled bool,
	claimsEnabled bool,
	host *component.ActivationHostClaimMetadata,
	componentConfig json.RawMessage,
) workflow.DesiredCollectorInstance {
	t.Helper()
	return workflow.DesiredCollectorInstance{
		InstanceID:    instanceID,
		CollectorKind: kind,
		Mode:          workflow.CollectorModeScheduled,
		Enabled:       enabled,
		ClaimsEnabled: claimsEnabled,
		Configuration: activationConfigJSONForTest(t, "dev.eshu.collectors."+string(kind), host, componentConfig),
	}
}

func TestConfigValidateRejectsDuplicateAWSHostScopeID(t *testing.T) {
	t.Parallel()

	sharedHost := &component.ActivationHostClaimMetadata{
		SourceSystem: "aws",
		Scope: component.ActivationHostClaimScope{
			ID:   "aws:123456789012:us-east-1",
			Kind: "region",
		},
	}
	cfg := Config{
		DeploymentMode: deploymentModeActive,
		ClaimsEnabled:  true,
		CollectorInstances: []workflow.DesiredCollectorInstance{
			desiredActivationInstance(t, "aws-cloud-core", scope.CollectorAWS, true, true, sharedHost, nil),
			desiredActivationInstance(t, "aws-cloud-ecr", scope.CollectorAWS, true, true, sharedHost, nil),
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want duplicate host.scope.id error")
	}
	msg := err.Error()
	for _, want := range []string{
		"aws-cloud-core",
		"aws-cloud-ecr",
		"aws",
		"aws:123456789012:us-east-1",
		"aws:<account_id>:<region>:<slice>",
		"allowed_services",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("Validate() error = %q, want substring %q", msg, want)
		}
	}
}

func TestConfigValidateRejectsCrossKindDuplicateHostScopeID(t *testing.T) {
	t.Parallel()

	sharedHost := &component.ActivationHostClaimMetadata{
		SourceSystem: "openssf-scorecard",
		Scope: component.ActivationHostClaimScope{
			ID:   "github.com/example/widgets",
			Kind: string(scope.KindRepository),
		},
	}
	cfg := Config{
		DeploymentMode: deploymentModeActive,
		ClaimsEnabled:  true,
		CollectorInstances: []workflow.DesiredCollectorInstance{
			desiredActivationInstance(t, "scorecard-primary", scope.CollectorKind("scorecard"), true, true, sharedHost, nil),
			desiredActivationInstance(t, "custom-ext-primary", scope.CollectorKind("custom_ext"), true, true, sharedHost, nil),
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil, want cross-kind duplicate host.scope.id error")
	}
	msg := err.Error()
	for _, want := range []string{
		"scorecard-primary",
		"custom-ext-primary",
		"scorecard",
		"custom_ext",
		"github.com/example/widgets",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("Validate() error = %q, want substring %q", msg, want)
		}
	}
}

func TestLoadConfigRejectsDuplicateHostScopeIDAcrossRegistryAndStaticJSON(t *testing.T) {
	t.Parallel()

	t.Run("duplicate in component registry", func(t *testing.T) {
		t.Parallel()

		home := installScorecardComponent(t)
		configPath := writeScorecardActivationConfig(t)
		enableScorecardComponent(t, home, component.Activation{
			InstanceID:    "scorecard-alpha",
			Mode:          "scheduled",
			ClaimsEnabled: true,
			ConfigPath:    configPath,
		})
		enableScorecardComponent(t, home, component.Activation{
			InstanceID:    "scorecard-beta",
			Mode:          "scheduled",
			ClaimsEnabled: true,
			ConfigPath:    configPath,
		})

		_, err := LoadConfig(componentCoordinatorEnv(home, nil))
		if err == nil {
			t.Fatal("LoadConfig() error = nil, want duplicate host.scope.id error")
		}
		msg := err.Error()
		for _, want := range []string{"scorecard-alpha", "scorecard-beta", "scorecard", "github.com/example/widgets"} {
			if !strings.Contains(msg, want) {
				t.Errorf("LoadConfig() error = %q, want substring %q", msg, want)
			}
		}
		if strings.Contains(msg, configPath) {
			t.Errorf("LoadConfig() error = %q, must not expose filesystem path %q", msg, configPath)
		}
	})

	t.Run("duplicate across registry and static JSON", func(t *testing.T) {
		t.Parallel()

		home := installScorecardComponent(t)
		enableScorecardComponent(t, home, component.Activation{
			InstanceID:    "scorecard-registry",
			Mode:          "scheduled",
			ClaimsEnabled: true,
			ConfigPath:    writeScorecardActivationConfig(t),
		})
		staticActivation := activationConfigJSONForTest(t, "dev.eshu.examples.other", &component.ActivationHostClaimMetadata{
			SourceSystem: "openssf-scorecard",
			Scope: component.ActivationHostClaimScope{
				ID:   "github.com/example/widgets",
				Kind: string(scope.KindRepository),
			},
		}, nil)
		staticJSON, err := json.Marshal([]map[string]any{{
			"instance_id":    "other-static",
			"collector_kind": "other_ext",
			"mode":           "scheduled",
			"enabled":        true,
			"claims_enabled": true,
			"configuration":  json.RawMessage(staticActivation),
		}})
		if err != nil {
			t.Fatalf("marshal static JSON: %v", err)
		}
		_, err = LoadConfig(componentCoordinatorEnv(home, map[string]string{
			"ESHU_COLLECTOR_INSTANCES_JSON": string(staticJSON),
		}))
		if err == nil {
			t.Fatal("LoadConfig() error = nil, want duplicate host.scope.id error across registry and static JSON")
		}
		msg := err.Error()
		for _, want := range []string{"scorecard-registry", "other-static", "github.com/example/widgets"} {
			if !strings.Contains(msg, want) {
				t.Errorf("LoadConfig() error = %q, want substring %q", msg, want)
			}
		}
	})
}

func TestConfigValidateRejectsMalformedAWSHostScopeID(t *testing.T) {
	t.Parallel()

	badScopeIDs := []string{
		"aws:",
		"aws:123456789012",
		"aws:123:us-east-1",
		"aws:12345678901a:us-east-1",
		"aws:123456789012:",
		"aws:123456789012::core",
		"aws:123456789012:us-east-1:",
		"aws:123456789012:us-east-1:Core",
		"aws:123456789012:us-east-1:core_slice",
		"aws:123456789012:us-east-1:core:extra",
		"aws:123456789012:US-EAST-1",
		"AWS:123456789012:us-east-1:core",
		"Aws:123456789012:us-east-1",
	}
	for _, scopeID := range badScopeIDs {
		t.Run(scopeID, func(t *testing.T) {
			t.Parallel()

			cfg := Config{
				DeploymentMode: deploymentModeActive,
				ClaimsEnabled:  true,
				CollectorInstances: []workflow.DesiredCollectorInstance{
					desiredActivationInstance(t, "aws-bad-scope", scope.CollectorAWS, true, true, &component.ActivationHostClaimMetadata{
						SourceSystem: "aws",
						Scope: component.ActivationHostClaimScope{
							ID:   scopeID,
							Kind: "region",
						},
					}, nil),
				},
			}
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() error = nil for malformed scope %q, want error", scopeID)
			}
			if !strings.Contains(err.Error(), "aws-bad-scope") || !strings.Contains(err.Error(), scopeID) {
				t.Errorf("Validate() error = %q, want instance id and scope id", err.Error())
			}
		})
	}
}

func TestConfigValidateAllowsValidAndExemptActivationHostScopes(t *testing.T) {
	t.Parallel()

	t.Run("distinct 4-part AWS service slices", func(t *testing.T) {
		t.Parallel()
		cfg := Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				desiredActivationInstance(t, "aws-core", scope.CollectorAWS, true, true, &component.ActivationHostClaimMetadata{
					SourceSystem: "aws",
					Scope:        component.ActivationHostClaimScope{ID: "aws:123456789012:us-east-1:core", Kind: "region"},
				}, nil),
				desiredActivationInstance(t, "aws-ecr", scope.CollectorAWS, true, true, &component.ActivationHostClaimMetadata{
					SourceSystem: "aws",
					Scope:        component.ActivationHostClaimScope{ID: "aws:123456789012:us-east-1:ecr", Kind: "region"},
				}, nil),
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}
	})

	t.Run("single-activation 3-part AWS regional scope", func(t *testing.T) {
		t.Parallel()
		cfg := Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				desiredActivationInstance(t, "aws-regional", scope.CollectorAWS, true, true, &component.ActivationHostClaimMetadata{
					SourceSystem: "aws",
					Scope:        component.ActivationHostClaimScope{ID: "aws:123456789012:us-east-1", Kind: "region"},
				}, nil),
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}
	})

	t.Run("non-aws prefix scope ID with aws sourceSystem stays allowed", func(t *testing.T) {
		t.Parallel()
		cfg := Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				desiredActivationInstance(t, "aws-component", scope.CollectorAWS, true, true, &component.ActivationHostClaimMetadata{
					SourceSystem: "aws",
					Scope:        component.ActivationHostClaimScope{ID: "component:aws-cloud-primary", Kind: "region"},
				}, nil),
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}
	})

	t.Run("disabled, non-claiming, and omitted-host activations do not collide", func(t *testing.T) {
		t.Parallel()
		sharedHost := &component.ActivationHostClaimMetadata{
			SourceSystem: "aws",
			Scope:        component.ActivationHostClaimScope{ID: "aws:123456789012:us-east-1", Kind: "region"},
		}
		cfg := Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				desiredActivationInstance(t, "aws-active", scope.CollectorAWS, true, true, sharedHost, nil),
				desiredActivationInstance(t, "aws-disabled", scope.CollectorAWS, false, true, sharedHost, nil),
				desiredActivationInstance(t, "aws-non-claiming", scope.CollectorAWS, true, false, sharedHost, nil),
				desiredActivationInstance(t, "aws-no-host-1", scope.CollectorAWS, true, true, nil, nil),
				desiredActivationInstance(t, "aws-no-host-2", scope.CollectorAWS, true, true, nil, nil),
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}
	})

	t.Run("derived-only go-modules activations may share host scope id", func(t *testing.T) {
		t.Parallel()
		sharedHost := &component.ActivationHostClaimMetadata{
			SourceSystem: string(scope.CollectorScannerWorker),
			Scope:        component.ActivationHostClaimScope{ID: "scanner:go-reachability", Kind: string(scope.CollectorScannerWorker)},
		}
		goModCfg := json.RawMessage(`{"derive_from_go_modules":{"enabled":true,"scan_interval":"24h"}}`)
		cfg := Config{
			DeploymentMode: deploymentModeActive,
			ClaimsEnabled:  true,
			CollectorInstances: []workflow.DesiredCollectorInstance{
				{
					InstanceID:    "go-reach-1",
					CollectorKind: scope.CollectorScannerWorker,
					Mode:          workflow.CollectorModeScheduled,
					Enabled:       true,
					ClaimsEnabled: true,
					Configuration: activationConfigJSONForTest(t, scannercomponent.IDGoReachability, sharedHost, goModCfg),
				},
				{
					InstanceID:    "go-reach-2",
					CollectorKind: scope.CollectorScannerWorker,
					Mode:          workflow.CollectorModeScheduled,
					Enabled:       true,
					ClaimsEnabled: true,
					Configuration: activationConfigJSONForTest(t, scannercomponent.IDGoReachability, sharedHost, goModCfg),
				},
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() error = %v, want nil", err)
		}
	})
}
