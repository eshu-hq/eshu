// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ObjectConditionSummary is the metadata-only view of one Kubernetes status
// condition (a Pod, Node, or other object's .status.conditions[] entry). It
// carries the condition's type, status, and machine-readable reason only —
// never the free-text message, which can echo operator or application data.
// Every field is optional so a partially populated condition still decodes.
type ObjectConditionSummary struct {
	// Type is the condition type, for example "Ready" or "PodScheduled".
	// Optional.
	Type *string `json:"type,omitempty"`

	// Status is the condition status: "True", "False", or "Unknown".
	// Optional.
	Status *string `json:"status,omitempty"`

	// Reason is the condition's CamelCase machine-readable reason, for
	// example "KubeletReady". Optional.
	Reason *string `json:"reason,omitempty"`
}

// PodSecurityContextSummary is the metadata-only view of a pod spec's
// securityContext plus the pod-level host namespace flags. It records posture
// booleans and numeric ids only; it never carries SELinux labels, seccomp
// profile bodies, or any value read from a Secret. Every field is optional so
// "not declared" stays distinct from an observed false or zero.
type PodSecurityContextSummary struct {
	// RunAsNonRoot is .spec.securityContext.runAsNonRoot. Optional.
	RunAsNonRoot *bool `json:"run_as_non_root,omitempty"`

	// RunAsUser is .spec.securityContext.runAsUser (an int64 uid in the
	// Kubernetes API). Optional.
	RunAsUser *int64 `json:"run_as_user,omitempty"`

	// FSGroup is .spec.securityContext.fsGroup (an int64 gid in the
	// Kubernetes API). Optional.
	FSGroup *int64 `json:"fs_group,omitempty"`

	// HostNetwork is .spec.hostNetwork. Optional.
	HostNetwork *bool `json:"host_network,omitempty"`

	// HostPID is .spec.hostPID. Optional.
	HostPID *bool `json:"host_pid,omitempty"`

	// HostIPC is .spec.hostIPC. Optional.
	HostIPC *bool `json:"host_ipc,omitempty"`
}

// ContainerSecurityContextSummary is the metadata-only view of one
// container's securityContext. It records posture booleans, the numeric uid,
// and Linux capability NAMES; it never carries any value read from a Secret.
// Every field is optional so "not declared" stays distinct from an observed
// false or zero.
type ContainerSecurityContextSummary struct {
	// Privileged is securityContext.privileged. Optional.
	Privileged *bool `json:"privileged,omitempty"`

	// AllowPrivilegeEscalation is securityContext.allowPrivilegeEscalation.
	// Optional.
	AllowPrivilegeEscalation *bool `json:"allow_privilege_escalation,omitempty"`

	// ReadOnlyRootFilesystem is securityContext.readOnlyRootFilesystem.
	// Optional.
	ReadOnlyRootFilesystem *bool `json:"read_only_root_filesystem,omitempty"`

	// RunAsNonRoot is securityContext.runAsNonRoot. Optional.
	RunAsNonRoot *bool `json:"run_as_non_root,omitempty"`

	// RunAsUser is securityContext.runAsUser (an int64 uid in the Kubernetes
	// API). Optional.
	RunAsUser *int64 `json:"run_as_user,omitempty"`

	// DroppedCapabilities are securityContext.capabilities.drop names, for
	// example "ALL". Optional.
	DroppedCapabilities []string `json:"dropped_capabilities,omitempty"`

	// AddedCapabilities are securityContext.capabilities.add names, for
	// example "NET_BIND_SERVICE". Optional.
	AddedCapabilities []string `json:"added_capabilities,omitempty"`
}
