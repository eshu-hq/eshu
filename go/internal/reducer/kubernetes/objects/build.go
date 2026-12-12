// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// argoTrackingAnnotation is the one annotation read: Argo CD's resource
// tracking id, "<app>:<group>/<kind>:<namespace>/<name>". Only the app name
// before the first ':' is kept; no annotation value is ever stored.
const argoTrackingAnnotation = "argocd.argoproj.io/tracking-id"

// built is one decoded object row plus the decoded cluster_id it claimed.
type built struct {
	object       pgkubernetes.Object
	claimedClust string
}

// header carries the identity fields every kind shares.
type header struct {
	objectID  string
	cluster   *string
	namespace *string
	name      *string
	uid       *string
	gvr       *string
	labels    map[string]string
}

// buildObject decodes one live (non-tombstone) object fact through its
// factschema seam and projects it into a row. A decode error is returned for
// the caller to quarantine or fail on.
func buildObject(env facts.Envelope) (built, error) {
	switch env.FactKind {
	case cloud.KubernetesPodTemplateFactKind:
		return buildPodTemplate(env)
	case cloud.KubernetesNamespaceFactKind:
		return buildNamespace(env)
	case cloud.KubernetesServiceFactKind:
		return buildService(env)
	case cloud.KubernetesIngressFactKind:
		return buildIngress(env)
	case cloud.KubernetesNodeFactKind:
		return buildNode(env)
	case cloud.KubernetesPersistentVolumeClaimFactKind:
		return buildPVC(env)
	case cloud.KubernetesPersistentVolumeFactKind:
		return buildPV(env)
	case cloud.KubernetesConfigMapMetadataFactKind:
		return buildConfigMap(env)
	case cloud.KubernetesSecretMetadataFactKind:
		return buildSecret(env)
	case cloud.KubernetesNetworkPolicyFactKind:
		return buildNetworkPolicy(env)
	case cloud.KubernetesHPAFactKind:
		return buildHPA(env)
	case cloud.KubernetesPDBFactKind:
		return buildPDB(env)
	case cloud.KubernetesExternalSecretFactKind:
		return buildExternalSecret(env)
	case cloud.KubernetesGatewayRouteFactKind:
		return buildGatewayRoute(env)
	case cloud.KubernetesGitOpsApplicationFactKind:
		return buildGitOpsApplication(env)
	case cloud.KubernetesPlatformResourceFactKind:
		return buildPlatformResource(env)
	default:
		return built{}, fmt.Errorf("kubernetes live objects projector does not handle fact kind %q", env.FactKind)
	}
}

// base builds the shared columns of one row.
func base(env facts.Envelope, kind string, h header) built {
	gvr := deref(h.gvr)
	apiVersion, _ := splitGVR(gvr)
	return built{
		claimedClust: strings.TrimSpace(deref(h.cluster)),
		object: pgkubernetes.Object{
			ObjectID:             strings.TrimSpace(h.objectID),
			FencingToken:         env.FencingToken,
			ObservedAt:           env.ObservedAt,
			Namespace:            deref(h.namespace),
			Kind:                 kind,
			APIVersion:           apiVersion,
			GroupVersionResource: gvr,
			Name:                 deref(h.name),
			UID:                  deref(h.uid),
			Labels:               copyLabels(h.labels),
		},
	}
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func copyLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		out[k] = v
	}
	return out
}

// argoAppFromAnnotations returns the Argo CD application name from the
// tracking-id annotation, or "" when absent or malformed.
func argoAppFromAnnotations(annotations map[string]string) string {
	raw := strings.TrimSpace(annotations[argoTrackingAnnotation])
	app, _, found := strings.Cut(raw, ":")
	if !found {
		return ""
	}
	return strings.TrimSpace(app)
}

// sortedStrings returns a trimmed, deduplicated, sorted copy without blanks.
func sortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// StripURLCredentials removes userinfo, the query string, and the fragment
// from a repository or API server URL, so a credential embedded anywhere in a
// GitOps source URL (user:pass@, ?token=, #secret, ;token=) is never stored.
//
// It fails closed: only two shapes keep anything. A hierarchical URL (scheme
// and host) loses its parsed userinfo, query, and fragment. A strict SCP-style
// git remote (user@host:path, see isSCPRemote) is kept as is. Any other value
// that still carries "@", "?", "#", or ";" after that, or that does not parse,
// is dropped, because the credential could sit in a part url.Parse did not
// recognize as userinfo (a schemeless PAT, a single-slash scheme typo, an
// opaque URL, or a path matrix parameter).
func StripURLCredentials(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if isSCPRemote(raw) {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	out := raw
	if parsed.Scheme != "" && parsed.Host != "" && parsed.Opaque == "" {
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		parsed.RawFragment = ""
		out = parsed.String()
	}
	if strings.ContainsAny(out, credentialBearingChars) {
		return ""
	}
	return out
}

// credentialBearingChars are the characters that can introduce userinfo, a
// query, a fragment, or a path matrix parameter.
const credentialBearingChars = "@?#;"

// isSCPRemote reports whether raw is a strict SCP-style git remote,
// user@host:path, whose user has no ":" or "/" (so it cannot hold a
// password) and whose user, host, and path carry no credential-bearing
// character.
func isSCPRemote(raw string) bool {
	at := strings.Index(raw, "@")
	if at <= 0 || strings.ContainsAny(raw[:at], ":/"+credentialBearingChars) {
		return false
	}
	host, path, ok := strings.Cut(raw[at+1:], ":")
	if !ok || host == "" || path == "" || strings.ContainsAny(host, "/"+credentialBearingChars) {
		return false
	}
	return !strings.ContainsAny(path, credentialBearingChars)
}

// summary is a metadata_summary builder that drops empty values, so the
// JSONB holds only fields the object actually carried.
type summary map[string]any

func (s summary) str(key string, v *string) {
	if value := deref(v); value != "" {
		s[key] = value
	}
}

func (s summary) strs(key string, v []string) {
	if values := sortedStrings(v); len(values) > 0 {
		s[key] = values
	}
}

func (s summary) i32(key string, v *int32) {
	if v != nil {
		s[key] = *v
	}
}

func (s summary) boolean(key string, v *bool) {
	if v != nil {
		s[key] = *v
	}
}

func (s summary) labels(key string, v map[string]string) {
	if len(v) > 0 {
		s[key] = copyLabels(v)
	}
}

func (s summary) list(key string, items []map[string]any) {
	if len(items) > 0 {
		s[key] = items
	}
}

func (s summary) value() map[string]any {
	if len(s) == 0 {
		return nil
	}
	return s
}
