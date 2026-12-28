// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

const (
	platformFamilyArgoCD = "argocd"
	// PlatformFamilyCrossplane is the kubernetes_live.platform_resource family
	// value for Crossplane control-plane and dynamic managed/composite resources.
	PlatformFamilyCrossplane = "crossplane"
	platformFamilyCrossplane = PlatformFamilyCrossplane
	platformFamilyKarpenter  = "karpenter"
	platformFamilyGrafana    = "grafana"

	platformResourceSchemaMajor = "1"
	maxKubernetesKindLength     = 63
)

// PlatformResource mirrors sdk/go/factschema/kuberneteslive/v1.PlatformResource
// field-for-field until the published eshu-sdk/factschema release carries
// kubernetes_live.platform_resource and lets this decode route through
// schemadecode like the sibling kubernetes_live kinds (#12643). Exported so
// kubernetes/objects and kubernetes/topology share one decoder and validator.
type PlatformResource struct {
	ObjectID             string                                    `json:"object_id"`
	ClusterID            *string                                   `json:"cluster_id,omitempty"`
	GroupVersionResource string                                    `json:"group_version_resource"`
	Family               string                                    `json:"family"`
	Kind                 string                                    `json:"kind"`
	Name                 *string                                   `json:"name,omitempty"`
	Namespace            *string                                   `json:"namespace,omitempty"`
	UID                  *string                                   `json:"uid,omitempty"`
	Labels               map[string]string                         `json:"labels,omitempty"`
	Conditions           []kuberneteslivev1.ObjectConditionSummary `json:"conditions,omitempty"`
	ArgoCD               *platformResourceArgoCDSummary            `json:"argocd,omitempty"`
	Crossplane           *PlatformResourceCrossplaneSummary        `json:"crossplane,omitempty"`
	Karpenter            *platformResourceKarpenterSummary         `json:"karpenter,omitempty"`
	Grafana              *platformResourceGrafanaSummary           `json:"grafana,omitempty"`
	CorrelationAnchors   []string                                  `json:"correlation_anchors,omitempty"`
}

type platformResourceArgoCDSummary struct {
	Description                   *string  `json:"description,omitempty"`
	SourceRepos                   []string `json:"source_repos,omitempty"`
	DestinationCount              *int32   `json:"destination_count,omitempty"`
	RoleCount                     *int32   `json:"role_count,omitempty"`
	ClusterResourceWhitelistCount *int32   `json:"cluster_resource_whitelist_count,omitempty"`
}

// PlatformResourceCrossplaneSummary carries Crossplane-specific metadata from
// a kubernetes_live.platform_resource payload.
type PlatformResourceCrossplaneSummary struct {
	PackageRef           *string  `json:"package_ref,omitempty"`
	DependsOnRefs        []string `json:"depends_on_refs,omitempty"`
	ProviderRefName      *string  `json:"provider_ref_name,omitempty"`
	CredentialSecretName *string  `json:"credential_secret_name,omitempty"`
	ClaimRefName         *string  `json:"claim_ref_name,omitempty"`
	CompositeRefName     *string  `json:"composite_ref_name,omitempty"`
}

type platformResourceKarpenterSummary struct {
	NodeClassRef     *string  `json:"node_class_ref,omitempty"`
	AMISelectorAlias *string  `json:"ami_selector_alias,omitempty"`
	RoleName         *string  `json:"role_name,omitempty"`
	RequirementKeys  []string `json:"requirement_keys,omitempty"`
	LimitKeys        []string `json:"limit_keys,omitempty"`
	DisruptionPolicy *string  `json:"disruption_policy,omitempty"`
}

type platformResourceGrafanaSummary struct {
	DashboardUID           *string           `json:"dashboard_uid,omitempty"`
	FolderRef              *string           `json:"folder_ref,omitempty"`
	InstanceSelectorLabels map[string]string `json:"instance_selector_labels,omitempty"`
}

var (
	errPlatformResourceRequiredString = errors.New("required string field missing or invalid")
	errPlatformResourceUnknownFamily  = errors.New("kubernetes_live.platform_resource family must be one of argocd, crossplane, karpenter, grafana")
	errPlatformResourceInvalidGVR     = errors.New("kubernetes_live.platform_resource group_version_resource must be group/version/resource")
	errPlatformResourceUnmappedGVR    = errors.New("kubernetes_live.platform_resource group_version_resource is not mapped for family")
	errPlatformResourceFamilyMismatch = errors.New("kubernetes_live.platform_resource family does not match group_version_resource")
	errPlatformResourceInvalidKind    = errors.New("kubernetes_live.platform_resource dynamic crossplane kind must be non-empty PascalCase")
)

func platformInputInvalid(field string, err error) error {
	return factdecode.NewFactDecodeError(
		cloud.KubernetesPlatformResourceFactKind,
		&factschema.DecodeError{
			FactKind:       cloud.KubernetesPlatformResourceFactKind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
			Err:            err,
		},
	)
}

func platformSchemaMajor(version string) string {
	major, _, _ := strings.Cut(strings.TrimSpace(version), ".")
	return major
}

// DecodePlatformResource decodes and validates the envelope header and base
// fields of a kubernetes_live.platform_resource fact. Fatal schema major skew
// wraps factschema.ErrUnsupportedSchemaMajor; malformed payloads classify as
// input_invalid for quarantine.
func DecodePlatformResource(env facts.Envelope) (PlatformResource, error) {
	if major := platformSchemaMajor(env.SchemaVersion); major != platformResourceSchemaMajor {
		return PlatformResource{}, factdecode.NewFactDecodeError(
			cloud.KubernetesPlatformResourceFactKind,
			&factschema.DecodeError{
				FactKind:       cloud.KubernetesPlatformResourceFactKind,
				Classification: factschema.ClassificationInputInvalid,
				Field:          "schema_version",
				Err:            fmt.Errorf("%w: kubernetes_live.platform_resource schema %q", factschema.ErrUnsupportedSchemaMajor, env.SchemaVersion),
			},
		)
	}
	if env.Payload == nil {
		return PlatformResource{}, platformInputInvalid("object_id", errPlatformResourceRequiredString)
	}
	for _, field := range []string{"object_id", "group_version_resource", "family", "kind"} {
		raw := env.Payload[field]
		if _, ok := raw.(string); !ok {
			return PlatformResource{}, platformInputInvalid(field, fmt.Errorf("%w: %s", errPlatformResourceRequiredString, field))
		}
	}
	rawBytes, err := json.Marshal(env.Payload)
	if err != nil {
		return PlatformResource{}, platformInputInvalid("", fmt.Errorf("encode platform_resource payload: %w", err))
	}
	var decoded PlatformResource
	if err := json.Unmarshal(rawBytes, &decoded); err != nil {
		field := ""
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			field = typeErr.Field
		}
		return PlatformResource{}, platformInputInvalid(field, fmt.Errorf("decode platform_resource payload: %w", err))
	}
	switch decoded.Family {
	case platformFamilyArgoCD, platformFamilyCrossplane, platformFamilyKarpenter, platformFamilyGrafana:
	default:
		return PlatformResource{}, platformInputInvalid("family", fmt.Errorf("%w: got %q", errPlatformResourceUnknownFamily, decoded.Family))
	}
	return decoded, nil
}

// ParsePlatformGVR strictly validates a CRD "group/version/resource" label.
// Platform custom resources always carry a non-empty API group, version, and
// resource segment with no surrounding whitespace.
func ParsePlatformGVR(gvr string) (group, version, resource string, ok bool) {
	if strings.TrimSpace(gvr) != gvr {
		return "", "", "", false
	}
	parts := strings.Split(gvr, "/")
	if len(parts) != 3 {
		return "", "", "", false
	}
	for _, p := range parts {
		if p == "" || strings.TrimSpace(p) != p {
			return "", "", "", false
		}
	}
	return parts[0], parts[1], parts[2], true
}

// isValidKubernetesKind reports whether kind is a valid non-empty PascalCase
// Kubernetes Kind identifier (leading ASCII uppercase letter followed by ASCII
// letters or digits, bounded to 63 bytes).
func isValidKubernetesKind(kind string) bool {
	if len(kind) == 0 || len(kind) > maxKubernetesKindLength {
		return false
	}
	if kind[0] < 'A' || kind[0] > 'Z' {
		return false
	}
	for i := 1; i < len(kind); i++ {
		if !isASCIIAlphaNum(kind[i]) {
			return false
		}
	}
	return true
}

func isASCIIAlphaNum(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

// isDeniedDynamicPlatformGroup blocks core, single-label built-in Kubernetes
// groups (apps, batch, policy, autoscaling, etc.), *.k8s.io / *.kubernetes.io
// groups, and static non-crossplane operator groups from the dynamic
// Crossplane path.
func isDeniedDynamicPlatformGroup(group string) bool {
	lower := strings.ToLower(group)
	if !strings.Contains(lower, ".") {
		return true
	}
	for _, root := range []string{
		"k8s.io",
		"kubernetes.io",
		"argoproj.io",
		"karpenter.sh",
		"karpenter.k8s.aws",
		"grafana.integreatly.org",
		"external-secrets.io",
	} {
		if lower == root || strings.HasSuffix(lower, "."+root) {
			return true
		}
	}
	return false
}

// ResolvePlatformResourceKind enforces the arbiter authority rule:
//   - For the seven static platform resources, the reducer validates BOTH the
//     authoritative API group and family, then derives kind strictly from
//     resourceKinds[resource].
//   - For non-crossplane families, any unmapped GVR is rejected.
//   - For family == "crossplane" only, an unmapped custom CRD GVR (must carry
//     a non-built-in DNS API group and non-reserved resource) accepts a
//     validated PascalCase payload kind.
func ResolvePlatformResourceKind(family, gvr, payloadKind string) (string, error) {
	group, _, resource, ok := ParsePlatformGVR(gvr)
	if !ok {
		return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: %q", errPlatformResourceInvalidGVR, gvr))
	}
	if rule, isStatic := platformResourceFamilies[resource]; isStatic {
		if family != rule.family {
			return "", platformInputInvalid("family", fmt.Errorf("%w: resource %q expects %q, got %q", errPlatformResourceFamilyMismatch, resource, rule.family, family))
		}
		if !rule.allowsGroup(group) {
			return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: group %q not authoritative for %q", errPlatformResourceUnmappedGVR, group, resource))
		}
		return resourceKinds[resource], nil
	}
	if family != platformFamilyCrossplane {
		return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: %q for family %q", errPlatformResourceUnmappedGVR, gvr, family))
	}
	if isDeniedDynamicPlatformGroup(group) {
		return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: group %q is denied for dynamic crossplane resources", errPlatformResourceUnmappedGVR, group))
	}
	if _, reservedStatic := resourceKinds[resource]; reservedStatic {
		return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: %q is a non-platform resource", errPlatformResourceUnmappedGVR, gvr))
	}
	if _, deniedCore := deniedDynamicPlatformResources[strings.ToLower(resource)]; deniedCore && !isAllowedCrossplaneManagedResource(group, resource) {
		return "", platformInputInvalid("group_version_resource", fmt.Errorf("%w: %q is a core/built-in resource", errPlatformResourceUnmappedGVR, gvr))
	}
	if !isValidKubernetesKind(payloadKind) {
		return "", platformInputInvalid("kind", fmt.Errorf("%w: got %q", errPlatformResourceInvalidKind, payloadKind))
	}
	return payloadKind, nil
}

func buildPlatformResource(env facts.Envelope) (built, error) {
	pr, err := DecodePlatformResource(env)
	if err != nil {
		return built{}, err
	}
	kind, err := ResolvePlatformResourceKind(pr.Family, pr.GroupVersionResource, pr.Kind)
	if err != nil {
		return built{}, err
	}
	gvr := pr.GroupVersionResource
	b := base(env, kind, header{
		objectID:  pr.ObjectID,
		cluster:   pr.ClusterID,
		namespace: pr.Namespace,
		name:      pr.Name,
		uid:       pr.UID,
		gvr:       &gvr,
		labels:    pr.Labels,
	})

	s := summary{}
	s["family"] = pr.Family
	conds := make([]map[string]any, 0, len(pr.Conditions))
	for _, c := range pr.Conditions {
		cs := summary{}
		cs.str("type", c.Type)
		cs.str("status", c.Status)
		cs.str("reason", c.Reason)
		if len(cs) > 0 {
			conds = append(conds, cs)
		}
	}
	s.list("conditions", conds)

	switch pr.Family {
	case platformFamilyArgoCD:
		if pr.ArgoCD != nil {
			as := summary{}
			as.str("description", pr.ArgoCD.Description)
			repos := make([]string, 0, len(pr.ArgoCD.SourceRepos))
			for _, rawRepo := range pr.ArgoCD.SourceRepos {
				if clean := StripURLCredentials(rawRepo); clean != "" {
					repos = append(repos, clean)
				}
			}
			as.strs("source_repos", repos)
			as.i32("destination_count", pr.ArgoCD.DestinationCount)
			as.i32("role_count", pr.ArgoCD.RoleCount)
			as.i32("cluster_resource_whitelist_count", pr.ArgoCD.ClusterResourceWhitelistCount)
			if v := as.value(); len(v) > 0 {
				s["argocd"] = v
			}
		}
	case platformFamilyCrossplane:
		if pr.Crossplane != nil {
			cs := summary{}
			if pr.Crossplane.PackageRef != nil {
				clean := StripPackageRefCredentials(*pr.Crossplane.PackageRef)
				cs.str("package_ref", &clean)
			}
			if len(pr.Crossplane.DependsOnRefs) > 0 {
				deps := make([]string, 0, len(pr.Crossplane.DependsOnRefs))
				for _, ref := range pr.Crossplane.DependsOnRefs {
					if clean := StripPackageRefCredentials(ref); clean != "" {
						deps = append(deps, clean)
					}
				}
				cs.strs("depends_on_refs", deps)
			}
			cs.str("provider_ref_name", pr.Crossplane.ProviderRefName)
			cs.str("credential_secret_name", pr.Crossplane.CredentialSecretName)
			cs.str("claim_ref_name", pr.Crossplane.ClaimRefName)
			cs.str("composite_ref_name", pr.Crossplane.CompositeRefName)
			if v := cs.value(); len(v) > 0 {
				s["crossplane"] = v
			}
		}
	case platformFamilyKarpenter:
		if pr.Karpenter != nil {
			ks := summary{}
			ks.str("node_class_ref", pr.Karpenter.NodeClassRef)
			ks.str("ami_selector_alias", pr.Karpenter.AMISelectorAlias)
			ks.str("role_name", pr.Karpenter.RoleName)
			ks.strs("requirement_keys", pr.Karpenter.RequirementKeys)
			ks.strs("limit_keys", pr.Karpenter.LimitKeys)
			ks.str("disruption_policy", pr.Karpenter.DisruptionPolicy)
			if v := ks.value(); len(v) > 0 {
				s["karpenter"] = v
			}
		}
	case platformFamilyGrafana:
		if pr.Grafana != nil {
			gs := summary{}
			gs.str("dashboard_uid", pr.Grafana.DashboardUID)
			gs.str("folder_ref", pr.Grafana.FolderRef)
			gs.labels("instance_selector_labels", pr.Grafana.InstanceSelectorLabels)
			if v := gs.value(); len(v) > 0 {
				s["grafana"] = v
			}
		}
	}

	b.object.MetadataSummary = s.value()
	return b, nil
}

// StripPackageRefCredentials strips embedded URL credentials only when ref
// carries a URL scheme (e.g. https://user:pass@host/path). Bare OCI digest
// references (registry/repo@sha256:...) contain '@' for the digest separator
// and are preserved verbatim.
func StripPackageRefCredentials(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if strings.Contains(trimmed, "://") {
		return StripURLCredentials(trimmed)
	}
	return trimmed
}
