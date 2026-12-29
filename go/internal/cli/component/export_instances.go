// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/scope"
	componentcore "github.com/eshu-hq/eshu/go/internal/workflow/component"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
)

// ExportInstancesOptions configures RunExportInstances.
type ExportInstancesOptions struct {
	Home                string
	Policy              componentcore.Policy
	StaticInstancesJSON string
	OutPath             string
	Platform            string
	ErrWriter           io.Writer
}

// exportedWorkflowInstance matches eshu-workflow's workflowv1.DesiredCollectorInstance
// wire JSON shape consumed by `/workflow-coordinator --instances-file`.
type exportedWorkflowInstance struct {
	InstanceID    string `json:"instance_id"`
	CollectorKind string `json:"collector_kind"`
	Mode          string `json:"mode"`
	Enabled       bool   `json:"enabled"`
	Bootstrap     bool   `json:"bootstrap,omitempty"`
	ClaimsEnabled bool   `json:"claims_enabled"`
	DisplayName   string `json:"display_name,omitempty"`
	Configuration string `json:"configuration"`
}

// RunExportInstances exports a workflow.v1-compatible `--instances-file` JSON
// array combining optional static instances with every verified, claims-enabled
// component activation installed in opts.Home.
func RunExportInstances(w io.Writer, opts ExportInstancesOptions) error {
	staticInstances, err := parseStaticWorkflowInstances(opts.StaticInstancesJSON)
	if err != nil {
		return err
	}
	platform := strings.TrimSpace(opts.Platform)
	if platform == "" {
		platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	componentInstances, err := exportComponentWorkflowInstances(opts.Home, opts.Policy, platform, opts.ErrWriter)
	if err != nil {
		return err
	}
	merged, err := mergeExportedWorkflowInstances(staticInstances, componentInstances)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(merged); err != nil {
		return fmt.Errorf("encode exported workflow instances: %w", err)
	}
	outPath := strings.TrimSpace(opts.OutPath)
	if outPath == "" || outPath == "-" {
		if _, err := w.Write(buf.Bytes()); err != nil {
			return fmt.Errorf("write exported workflow instances: %w", err)
		}
		return nil
	}
	if err := writeInstancesFileAtomically(outPath, buf.Bytes()); err != nil {
		return err
	}
	return writef(w, "exported %d workflow collector instances to %s\n", len(merged), outPath)
}

func parseStaticWorkflowInstances(raw string) ([]exportedWorkflowInstance, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	type rawStaticInstance struct {
		InstanceID    string          `json:"instance_id"`
		CollectorKind string          `json:"collector_kind"`
		Mode          string          `json:"mode"`
		Enabled       bool            `json:"enabled"`
		Bootstrap     bool            `json:"bootstrap,omitempty"`
		ClaimsEnabled bool            `json:"claims_enabled"`
		DisplayName   string          `json:"display_name,omitempty"`
		Configuration json.RawMessage `json:"configuration"`
	}
	var decoded []rawStaticInstance
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return nil, fmt.Errorf("parse static collector instances JSON: %w", err)
	}
	out := make([]exportedWorkflowInstance, 0, len(decoded))
	for i, item := range decoded {
		if strings.TrimSpace(item.InstanceID) == "" {
			return nil, fmt.Errorf("static collector instance %d: instance_id is required", i)
		}
		if strings.TrimSpace(item.CollectorKind) == "" {
			return nil, fmt.Errorf("static collector instance %q: collector_kind is required", item.InstanceID)
		}
		mode := strings.TrimSpace(item.Mode)
		if !isValidWorkflowMode(mode) {
			return nil, fmt.Errorf("static collector instance %q: unsupported mode %q", item.InstanceID, mode)
		}
		cfg, err := normalizeStaticConfiguration(item.Configuration)
		if err != nil {
			return nil, fmt.Errorf("static collector instance %q configuration: %w", item.InstanceID, err)
		}
		out = append(out, exportedWorkflowInstance{
			InstanceID:    strings.TrimSpace(item.InstanceID),
			CollectorKind: strings.TrimSpace(item.CollectorKind),
			Mode:          mode,
			Enabled:       item.Enabled,
			Bootstrap:     item.Bootstrap,
			ClaimsEnabled: item.ClaimsEnabled,
			DisplayName:   strings.TrimSpace(item.DisplayName),
			Configuration: cfg,
		})
	}
	return out, nil
}

func isValidWorkflowMode(mode string) bool {
	switch mode {
	case "scheduled", "continuous", "manual", "webhook":
		return true
	default:
		return false
	}
}

func normalizeStaticConfiguration(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", fmt.Errorf("decode string configuration: %w", err)
		}
		inner := bytes.TrimSpace([]byte(s))
		if len(inner) == 0 {
			return "", nil
		}
		if inner[0] != '{' {
			return "", fmt.Errorf("configuration must be a JSON object")
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, inner); err != nil {
			return "", fmt.Errorf("compact string configuration: %w", err)
		}
		return compact.String(), nil
	}
	if trimmed[0] != '{' {
		return "", fmt.Errorf("configuration must be a JSON object")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", fmt.Errorf("compact object configuration: %w", err)
	}
	return compact.String(), nil
}

func exportComponentWorkflowInstances(
	home string,
	policy componentcore.Policy,
	platform string,
	errW io.Writer,
) ([]exportedWorkflowInstance, error) {
	trimmedHome := strings.TrimSpace(home)
	if trimmedHome == "" {
		return nil, nil
	}
	registry := componentcore.NewRegistry(trimmedHome)
	readback, err := registry.Readback(policy)
	if err != nil {
		return nil, fmt.Errorf("read component registry: %w", err)
	}
	instances := make([]exportedWorkflowInstance, 0)
	for _, entry := range readback {
		if entry.Error != nil || entry.Verification == nil || !entry.Verification.Allowed {
			if entryHasClaimsEnabledActivation(entry) {
				return nil, fmt.Errorf(
					"component %q (%s) has claims-enabled activation(s) but failed trust verification: %s",
					entry.ID,
					entry.Version,
					describeReadbackDenial(entry),
				)
			}
			continue
		}
		if !entryHasClaimsEnabledActivation(entry) {
			continue
		}
		manifest, err := registry.LoadInstalledManifestForActivation(entry.ID, entry.Version)
		if err != nil {
			return nil, fmt.Errorf("load component manifest %q: %w", entry.ID, err)
		}
		if err := scannercomponent.VerifySeededArtifact(manifest); err != nil {
			return nil, fmt.Errorf("verify seeded scanner manifest for %q: %w", entry.ID, err)
		}
		if err := scannercomponent.VerifySatelliteSeededArtifact(manifest, platform); err != nil {
			return nil, fmt.Errorf("verify seeded satellite manifest for %q: %w", entry.ID, err)
		}
		if len(manifest.Spec.CollectorKinds) != 1 {
			return nil, fmt.Errorf(
				"component %q hosted activation requires exactly one collector kind, got %d",
				manifest.Metadata.ID,
				len(manifest.Spec.CollectorKinds),
			)
		}
		collectorKind := scope.CollectorKind(strings.TrimSpace(manifest.Spec.CollectorKinds[0]))
		for _, act := range entry.Activations {
			if !act.ClaimsEnabled {
				continue
			}
			instanceID := strings.TrimSpace(act.InstanceID)
			if instanceID == "" {
				return nil, fmt.Errorf("component %q has claims-enabled activation with blank instance_id", manifest.Metadata.ID)
			}
			mode := strings.TrimSpace(act.Mode)
			if !isValidWorkflowMode(mode) {
				return nil, fmt.Errorf("component %q activation %q has unsupported mode %q", manifest.Metadata.ID, instanceID, mode)
			}
			if configPath := strings.TrimSpace(act.ConfigPath); configPath != "" {
				if _, statErr := os.Stat(configPath); errors.Is(statErr, os.ErrNotExist) {
					if errW != nil {
						_, _ = fmt.Fprintf(errW, "warning: skipping stale activation %q for component %q: config file %q does not exist\n", instanceID, manifest.Metadata.ID, configPath)
					}
					continue
				}
			}
			cfgJSON, err := buildExportedActivationConfig(entry, manifest, act, collectorKind)
			if err != nil {
				return nil, err
			}
			instances = append(instances, exportedWorkflowInstance{
				InstanceID:    instanceID,
				CollectorKind: string(collectorKind),
				Mode:          mode,
				Enabled:       true,
				ClaimsEnabled: true,
				DisplayName:   strings.TrimSpace(manifest.Metadata.Name),
				Configuration: cfgJSON,
			})
		}
	}
	return instances, nil
}

func describeReadbackDenial(entry componentcore.RegistryReadbackComponent) string {
	if entry.Error != nil && strings.TrimSpace(entry.Error.Message) != "" {
		return strings.TrimSpace(entry.Error.Message)
	}
	if entry.Verification == nil {
		return "trust policy is not configured (pass --trust-mode allowlist with allowlists)"
	}
	if reason := strings.TrimSpace(entry.Verification.Reason); reason != "" {
		return reason
	}
	return "verification denied"
}

func entryHasClaimsEnabledActivation(entry componentcore.RegistryReadbackComponent) bool {
	for _, act := range entry.Activations {
		if act.ClaimsEnabled {
			return true
		}
	}
	return false
}

func buildExportedActivationConfig(
	entry componentcore.RegistryReadbackComponent,
	manifest componentcore.Manifest,
	act componentcore.Activation,
	collectorKind scope.CollectorKind,
) (string, error) {
	file, err := componentcore.LoadActivationRuntimeFile(act.ConfigPath)
	if err != nil {
		return "", fmt.Errorf(
			"load component activation runtime file for %q: %w",
			strings.TrimSpace(act.InstanceID),
			err,
		)
	}
	cfg := activation.Config{
		SchemaVersion:    activation.ConfigSchema,
		ComponentID:      manifest.Metadata.ID,
		ComponentVersion: manifest.Metadata.Version,
		Publisher:        manifest.Metadata.Publisher,
		ManifestDigest:   entry.ManifestDigest,
		ConfigHandle:     componentcore.ActivationConfigHandle(manifest.Metadata.ID, manifest.Metadata.Version, act),
		Runtime: activation.RuntimeConfig{
			SDKProtocol: manifest.Spec.Runtime.SDKProtocol,
			Adapter:     manifest.Spec.Runtime.Adapter,
		},
	}
	if file.ScanInterval != "" {
		encoded, err := json.Marshal(file.ScanInterval)
		if err != nil {
			return "", fmt.Errorf("encode component activation scan_interval for %q: %w", strings.TrimSpace(act.InstanceID), err)
		}
		cfg.ScanInterval = encoded
	}
	if file.HasHost {
		host := file.Host
		cfg.Host = &host
	}
	if activationCarriesComponentConfig(collectorKind, manifest.Metadata.ID) {
		block, err := file.ConfigJSON()
		if err != nil {
			return "", fmt.Errorf("load component activation config block for %q: %w", strings.TrimSpace(act.InstanceID), err)
		}
		cfg.ComponentConfig = block
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("encode component activation configuration for %q: %w", strings.TrimSpace(act.InstanceID), err)
	}
	return string(raw), nil
}

func activationCarriesComponentConfig(kind scope.CollectorKind, componentID string) bool {
	if kind == scope.CollectorVulnerabilityIntelligence || kind == scope.CollectorTerraformState || kind == scope.CollectorAWS {
		return true
	}
	return kind == scope.CollectorScannerWorker && strings.TrimSpace(componentID) == scannercomponent.IDGoReachability
}

func mergeExportedWorkflowInstances(
	staticInstances []exportedWorkflowInstance,
	componentInstances []exportedWorkflowInstance,
) ([]exportedWorkflowInstance, error) {
	merged := make([]exportedWorkflowInstance, 0, len(staticInstances)+len(componentInstances))
	seen := make(map[string]struct{}, len(staticInstances)+len(componentInstances))
	for _, inst := range append(append([]exportedWorkflowInstance(nil), staticInstances...), componentInstances...) {
		if _, dup := seen[inst.InstanceID]; dup {
			return nil, fmt.Errorf("duplicate collector instance %q", inst.InstanceID)
		}
		seen[inst.InstanceID] = struct{}{}
		merged = append(merged, inst)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].InstanceID < merged[j].InstanceID
	})
	return merged, nil
}

func writeInstancesFileAtomically(outPath string, data []byte) error {
	dir := filepath.Dir(outPath)
	// #nosec G301 -- non-secret desired-instance JSON output directory shared across init and distroless nonroot (uid 65532/10001) containers.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create output directory for %q: %w", outPath, err)
	}
	tmp, err := os.CreateTemp(dir, ".instances-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp output file for %q: %w", outPath, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp output file for %q: %w", outPath, err)
	}
	// #nosec G302 -- 0o644 is intentional: non-secret desired-instance JSON must be readable across initContainer (uid 0/10001) and distroless eshu-workflow satellite container (uid 65532/10001).
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp output file for %q: %w", outPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp output file for %q: %w", outPath, err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return fmt.Errorf("rename temp output file to %q: %w", outPath, err)
	}
	cleanup = false
	return nil
}
