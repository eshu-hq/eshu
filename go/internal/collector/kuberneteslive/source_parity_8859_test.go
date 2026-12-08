// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kuberneteslive parity pin for #8859 (source-parity acceptance,
// in-tree side).
//
// These tests prove the CURRENT in-tree source behavior that the #4047
// cutover gate must reproduce exactly: the same scopes, kinds, stable keys,
// fencing tokens, and in-band failure signals, whether the facts come from a
// live snapshot or from the checked-in cassette
// (testdata/8859-parity-kubernetes-live.json, cut from a live run with the
// same fixed clock). The #6710 compatibility harness reuses this pack: the
// live side is the oracle, the cassette is the recorded expectation.
//
// Out of scope here (core-owned, recorded for the external producer):
// grant revocation enforcement (#8859) and durable
// commit/lease semantics owned by the ingestion store and workflow control
// store. The in-tree path pins the emission half; the external path must
// additionally fail closed on missing, expired, or revoked grants.
//
// Claim-driven collection is deferred for this collector (no ClaimedService
// wiring in go/cmd/collector-kubernetes-live); the claim seam is mapped under #8859.
package kuberneteslive

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/access/posture"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
)

var parity8859ObservedAt = time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)

// parity8859LiveSource rebuilds the exact source the cassette fixture was cut
// from: same targets, same fake evidence, same fixed clock, so scope IDs,
// generation IDs, and stable keys reproduce deterministically.
func parity8859LiveSource(t *testing.T) *Source {
	t.Helper()

	full := &fakeClient{
		namespaces: ListResult[ObjectMeta]{Items: []ObjectMeta{{
			Version: "v1", Resource: "namespaces",
			Name: "payments", UID: "uid-ns-payments",
			Labels: map[string]string{"environment": "staging"},
		}}},
		deployments: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta: ObjectMeta{
				APIGroup: "apps", Version: "v1", Resource: "deployments",
				Namespace: "payments", Name: "checkout", UID: "uid-deploy-full",
				Labels: map[string]string{"app": "checkout"},
			},
			ServiceAccount: "checkout-sa",
			Selector:       map[string]string{"app": "checkout"},
			Containers: []ContainerSummary{{
				Name: "app", Image: "ghcr.io/parity/checkout:1.2.3",
				Ports: []int32{8080}, EnvKeys: []string{"PORT", "DB_PASSWORD"},
			}},
		}}},
		replicasets: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta: ObjectMeta{
				APIGroup: "apps", Version: "v1", Resource: "replicasets",
				Namespace: "payments", Name: "checkout-rs", UID: "uid-rs-full",
				OwnerReferences: []OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "checkout", UID: "uid-deploy-full"}},
			},
			Containers: []ContainerSummary{{Name: "app", Image: "ghcr.io/parity/checkout:1.2.3"}},
		}}},
		statefulsets: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta: ObjectMeta{
				APIGroup: "apps", Version: "v1", Resource: "statefulsets",
				Namespace: "payments", Name: "checkout-db", UID: "uid-ss-full",
			},
			Containers: []ContainerSummary{{Name: "db", Image: "ghcr.io/parity/db:4.5.6"}},
		}}},
		pods: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta: ObjectMeta{
				Version: "v1", Resource: "pods",
				Namespace: "payments", Name: "checkout-pod", UID: "uid-pod-full",
				Labels:          map[string]string{"app": "checkout"},
				OwnerReferences: []OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "checkout-rs", UID: "uid-rs-full"}},
			},
			ServiceAccount: "checkout-sa",
			Containers: []ContainerSummary{{
				Name: "app", Image: "ghcr.io/parity/checkout:1.2.3",
				ResolvedImageDigest: "ghcr.io/parity/checkout@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			}},
		}}},
		services: ListResult[ServiceObject]{Items: []ServiceObject{{
			Meta: ObjectMeta{
				Version: "v1", Resource: "services",
				Namespace: "payments", Name: "checkout-svc", UID: "uid-svc-full",
			},
			Selector: map[string]string{"app": "checkout"},
		}}},
		// No ingresses: the ingress group (networking.k8s.io) is not a
		// documented safe host form, so the recorder's private-data belt
		// refuses a cassette containing it. Ingress-to-service emission
		// stays pinned by TestSourceHappyPathEmitsTypedFacts; see #8859 for the fixture-scope note.
		serviceAccounts: ListResult[ServiceAccountObject]{Items: []ServiceAccountObject{{
			Meta: ObjectMeta{
				Version: "v1", Resource: "serviceaccounts",
				Namespace: "payments", Name: "checkout-sa", UID: "uid-sa-full",
			},
			AnnotationKeys:              []string{"eks.amazonaws.com/role-arn"},
			IRSAAnnotation:              "arn:aws:iam::123456789012:role/parity-role",
			GCPServiceAccountAnnotation: "parity-sa@parity-project.iam.gserviceaccount.com",
			AutomountToken:              parity8859BoolPtr(true),
			SecretRefCount:              1,
		}}},
		// No roles, cluster roles, or bindings: the RBAC group
		// (rbac.authorization.k8s.io) is not a documented safe host form,
		// so the recorder's private-data belt refuses a cassette
		// containing it. RBAC emission stays pinned by
		// secrets_iam_source_test.go (#8859).
	}

	hostile := &fakeClient{
		namespaces: ListResult[ObjectMeta]{Items: []ObjectMeta{{
			Version: "v1", Resource: "namespaces",
			Name: "default", UID: "uid-ns-default",
		}}},
		// Forbidden deployment list: the snapshot stays partial and carries
		// the in-band warning evidence instead of failing.
		deployments: ListResult[WorkloadObject]{Partial: true, Reason: WarningForbiddenResource},
		pods: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta: ObjectMeta{
				Version: "v1", Resource: "pods",
				Namespace: "default", Name: "orphan", UID: "uid-orphan",
				// The owner is outside the collected set: ambiguity evidence,
				// never an invented identity.
				OwnerReferences: []OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "gone", UID: "uid-gone"}},
			},
			// Env var NAMES only; the model has no field for values, so a
			// hostile name still cannot leak a value.
			Containers: []ContainerSummary{{Name: "app", Image: "ghcr.io/parity/orphan:0.0.1", EnvKeys: []string{"DB_PASSWORD"}}},
		}}},
	}

	clients := map[string]*fakeClient{
		"parity-full":    full,
		"parity-hostile": hostile,
	}
	return &Source{
		Config: Config{
			CollectorInstanceID: "k8s-parity-8859",
			Clusters: []ClusterTarget{
				{
					ClusterID:       "parity-full",
					Provider:        "eks",
					GCPWorkloadPool: "parity-project.svc.id.goog",
					Environment:     "staging",
					FencingToken:    7,
					SourceURI:       "https://api.parity-full.example.test:6443",
				},
				{
					ClusterID:    "parity-hostile",
					FencingToken: 9,
					// Credential-bearing URI: userinfo and secret query keys
					// must be sanitized before emission.
					SourceURI: "https://svc:HOSTILESECRET@api.parity-hostile.example.test/cluster?token=HOSTILETOKEN&region=us-east-1",
				},
			},
		},
		ClientFactory: ClientFactoryFunc(func(_ context.Context, target ClusterTarget) (Client, error) {
			client, ok := clients[target.ClusterID]
			if !ok {
				return nil, context.DeadlineExceeded
			}
			return client, nil
		}),
		Clock: func() time.Time { return parity8859ObservedAt },
	}
}

func parity8859BoolPtr(value bool) *bool { return &value }

func parity8859KindMultiset(envelopes []facts.Envelope) map[string]int {
	counts := map[string]int{}
	for _, envelope := range envelopes {
		counts[envelope.FactKind]++
	}
	return counts
}

// parity8859WantCollectorKind pins the dual-collector-kind emission of this
// source: kubernetes_live.* facts carry CollectorKind, while the
// secrets/IAM posture facts it also emits carry posture.CollectorKind
// ("secrets_iam_posture"). The extracted producer must preserve both.
func parity8859WantCollectorKind(factKind string) string {
	if strings.HasPrefix(factKind, "kubernetes_live.") {
		return CollectorKind
	}
	return posture.CollectorKind
}

func parity8859StableKeys(envelopes []facts.Envelope) []string {
	keys := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		keys = append(keys, envelope.StableFactKey)
	}
	slices.Sort(keys)
	return keys
}

// parity8859CanonicalJSON renders a payload deterministically (encoding/json
// sorts map keys), so live-vs-cassette byte comparison survives the
// int/float64 JSON round-trip instead of failing on Go type identity.
func parity8859CanonicalJSON(t *testing.T, payload map[string]any) []byte {
	t.Helper()

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return raw
}

// TestKubernetesLive8859ParityLiveAgreesWithCassette is the source-parity pin:
// the live snapshot and the checked-in cassette agree scope by scope on scope
// ID, generation ID, fact-kind multiset, stable keys, schema versions,
// collector kind, fencing tokens, and canonical payload bytes. A cutover
// candidate must reproduce this same agreement against the same fixture.
func TestKubernetesLive8859ParityLiveAgreesWithCassette(t *testing.T) {
	t.Parallel()

	recorded, err := cassette.NewSource("testdata/8859-parity-kubernetes-live.json")
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	type snapshot struct {
		scopeID      string
		generationID string
		kinds        map[string]int
		keys         []string
		attrs        map[string]string
		payloads     map[string][]byte
		envelopes    []facts.Envelope
	}

	// attrKey binds the host-enforced boundary attributes to the stable key
	// so the cassette pins what admission and grant checks key on.
	attrKey := func(envelope facts.Envelope) string {
		return envelope.StableFactKey + "\x00" + envelope.FactKind + "\x00" +
			envelope.SchemaVersion + "\x00" + strconv.FormatInt(envelope.FencingToken, 10)
	}
	var want []snapshot
	for {
		collected, ok, err := recorded.Next(context.Background())
		if err != nil {
			t.Fatalf("cassette Next() error = %v", err)
		}
		if !ok {
			break
		}
		envelopes := drain(t, collected.Facts)
		if len(envelopes) == 0 {
			t.Fatalf("cassette scope %q has no facts", collected.Scope.ScopeID)
		}
		for _, envelope := range envelopes {
			if envelope.GenerationID != collected.Generation.GenerationID {
				t.Fatalf("cassette fact generation %q != scope generation %q", envelope.GenerationID, collected.Generation.GenerationID)
			}
		}
		attrs := map[string]string{}
		payloads := map[string][]byte{}
		for _, envelope := range envelopes {
			attrs[envelope.StableFactKey] = attrKey(envelope)
			payloads[envelope.StableFactKey] = parity8859CanonicalJSON(t, envelope.Payload)
		}
		want = append(want, snapshot{
			scopeID:      collected.Scope.ScopeID,
			generationID: collected.Generation.GenerationID,
			kinds:        parity8859KindMultiset(envelopes),
			keys:         parity8859StableKeys(envelopes),
			attrs:        attrs,
			payloads:     payloads,
			envelopes:    envelopes,
		})
	}
	if len(want) != 2 {
		t.Fatalf("cassette scopes = %d, want 2 (parity-full, parity-hostile)", len(want))
	}

	// Index by scope ID: the canonical cassette sorts scopes by scope_id
	// while the live source yields clusters in configuration order, so the
	// comparison is order-insensitive by design.
	byScope := map[string]snapshot{}
	for _, s := range want {
		byScope[s.scopeID] = s
	}
	live := parity8859LiveSource(t)
	yielded := 0
	for i := 0; ; i++ {
		collected, ok, err := live.Next(context.Background())
		if err != nil {
			t.Fatalf("live Next()[%d] error = %v", i, err)
		}
		if !ok {
			// The false already consumed the batch-exhaust signal (the
			// counter resets on exhaust, so a further call would start a
			// new batch); the count below proves exact exhaustion.
			break
		}
		yielded++
		expected, ok := byScope[collected.Scope.ScopeID]
		if !ok {
			t.Fatalf("live Next()[%d] scope %q not in cassette", i, collected.Scope.ScopeID)
		}
		delete(byScope, collected.Scope.ScopeID)
		// The canonical cassette derives generation_id deterministically
		// from scope_id (replay.Canonicalize DerivedKeys), so it cannot
		// equal the live observedAt-derived ID by design. Both sides pin
		// the same contract instead: every envelope shares its scope's
		// generation ID. Cross-run determinism of the live ID is pinned
		// by TestKubernetesLive8859ParityDuplicateDeliveryIsStable.
		if collected.Generation.GenerationID == "" {
			t.Fatalf("live scope %q has a blank generation ID", expected.scopeID)
		}
		envelopes := drain(t, collected.Facts)
		for _, envelope := range envelopes {
			if envelope.GenerationID != collected.Generation.GenerationID {
				t.Fatalf("live fact generation %q != scope generation %q", envelope.GenerationID, collected.Generation.GenerationID)
			}
		}
		if !maps.Equal(parity8859KindMultiset(envelopes), expected.kinds) {
			t.Fatalf("live kinds = %v, want %v", parity8859KindMultiset(envelopes), expected.kinds)
		}
		if !slices.Equal(parity8859StableKeys(envelopes), expected.keys) {
			t.Fatalf("live stable keys differ from cassette for scope %q", expected.scopeID)
		}
		gotAttrs := map[string]string{}
		for _, envelope := range envelopes {
			gotAttrs[envelope.StableFactKey] = attrKey(envelope)
		}
		if !maps.Equal(gotAttrs, expected.attrs) {
			t.Fatalf("live boundary attributes differ from cassette for scope %q", expected.scopeID)
		}
		for _, envelope := range envelopes {
			wantPayload, ok := expected.payloads[envelope.StableFactKey]
			if !ok {
				t.Fatalf("live stable key %q has no cassette payload for scope %q", envelope.StableFactKey, expected.scopeID)
			}
			if got := parity8859CanonicalJSON(t, envelope.Payload); !bytes.Equal(got, wantPayload) {
				t.Fatalf("live payload differs from cassette for scope %q stable key %q", expected.scopeID, envelope.StableFactKey)
			}
		}
		for _, envelope := range envelopes {
			if envelope.CollectorKind != parity8859WantCollectorKind(envelope.FactKind) {
				t.Fatalf("CollectorKind = %q, want %q for kind %q", envelope.CollectorKind, parity8859WantCollectorKind(envelope.FactKind), envelope.FactKind)
			}
		}
	}
	if yielded != len(want) {
		t.Fatalf("live yielded %d scopes, want %d", yielded, len(want))
	}
	if len(byScope) != 0 {
		t.Fatalf("cassette scopes never yielded live: %v", slices.Sorted(maps.Keys(byScope)))
	}

	union := map[string]bool{}
	for _, s := range want {
		for kind := range s.kinds {
			union[kind] = true
		}
	}
	// The in-tree collector emits these four kubernetes_live kinds. The
	// registry also carries the #12230 object kinds, which the SDK extension
	// emits and this source never does, so the pack is pinned to the four.
	inTreeKinds := []string{
		cloud.KubernetesNamespaceFactKind,
		cloud.KubernetesPodTemplateFactKind,
		cloud.KubernetesRelationshipFactKind,
		cloud.KubernetesWarningFactKind,
	}
	for _, kind := range inTreeKinds {
		if _, ok := cloud.KubernetesLiveSchemaVersion(kind); !ok {
			t.Fatalf("in-tree kind %q is not in the kubernetes_live registry", kind)
		}
		if !union[kind] {
			t.Fatalf("cassette covers no %q fact; parity pack must span all 4 in-tree kubernetes_live kinds", kind)
		}
	}
	for kind := range union {
		if strings.HasPrefix(kind, "kubernetes_live.") && !slices.Contains(inTreeKinds, kind) {
			t.Fatalf("cassette carries %q, which the in-tree collector does not emit", kind)
		}
	}
	// The source also emits secrets/IAM posture facts; the pack must pin
	// the service-account, identity-use, IRSA, GCP binding, and coverage
	// evidence it carries. (RBAC role/binding facts are recorder-excluded
	// above and stay pinned by secrets_iam_source_test.go.)
	for _, kind := range []string{
		factsidentity.KubernetesServiceAccountFactKind,
		factsidentity.KubernetesServiceAccountTokenPostureFactKind,
		factsidentity.KubernetesWorkloadIdentityUseFactKind,
		factsidentity.EKSIRSAAnnotationFactKind,
		factsidentity.KubernetesGCPWorkloadIdentityBindingFactKind,
		factsidentity.SecretsIAMCoverageWarningFactKind,
	} {
		if !union[kind] {
			t.Fatalf("cassette covers no %q fact; parity pack must pin the posture evidence", kind)
		}
	}
}

// TestKubernetesLive8859ParityDuplicateDeliveryIsStable pins duplicate safety:
// two identical poll batches emit identical generation IDs and stable-key
// sets per scope, so a redelivered generation commits idempotently at the
// core boundary. Both scopes (parity-full, parity-hostile) are pinned on one
// source, which also exercises the batch-exhaust reset between polls.
func TestKubernetesLive8859ParityDuplicateDeliveryIsStable(t *testing.T) {
	t.Parallel()

	src := parity8859LiveSource(t)
	var batches [2]map[string][]string
	var genIDs [2]map[string]string
	for b := range batches {
		batches[b] = map[string][]string{}
		genIDs[b] = map[string]string{}
		for {
			gen, ok, err := src.Next(context.Background())
			if err != nil {
				t.Fatalf("batch %d Next() error = %v", b, err)
			}
			if !ok {
				break
			}
			batches[b][gen.Scope.ScopeID] = parity8859StableKeys(drain(t, gen.Facts))
			genIDs[b][gen.Scope.ScopeID] = gen.Generation.GenerationID
		}
		if len(batches[b]) != 2 {
			t.Fatalf("batch %d yielded %d scopes, want 2 (parity-full, parity-hostile)", b, len(batches[b]))
		}
	}
	if !maps.Equal(genIDs[0], genIDs[1]) {
		t.Fatalf("duplicate GenerationIDs differ: %v then %v; same instant must re-derive identically", genIDs[0], genIDs[1])
	}
	for scope, keys := range batches[0] {
		again, ok := batches[1][scope]
		if !ok {
			t.Fatalf("redelivered batch is missing scope %q", scope)
		}
		if !slices.Equal(keys, again) {
			t.Fatalf("duplicate snapshots emit different stable keys for scope %q; redelivery would not be idempotent", scope)
		}
	}
}

// TestKubernetesLive8859ParityInTreeNeedsNoGrant documents the deliberate
// delegation delta: the in-tree first-party path emits with no grant lookup,
// so this asserts emission succeeds grant-free. The extracted producer must
// instead fail closed on a missing, expired, or revoked grant
// (#8859); the fencing token and collector kind on every
// envelope are the host-side inputs that enforcement keys on.
func TestKubernetesLive8859ParityInTreeNeedsNoGrant(t *testing.T) {
	t.Parallel()

	collected, ok, err := parity8859LiveSource(t).Next(context.Background())
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if !ok {
		t.Fatal("Next() ok = false, want grant-free in-tree emission")
	}
	for _, envelope := range drain(t, collected.Facts) {
		if envelope.CollectorKind != parity8859WantCollectorKind(envelope.FactKind) {
			t.Fatalf("CollectorKind = %q, want %q for kind %q", envelope.CollectorKind, parity8859WantCollectorKind(envelope.FactKind), envelope.FactKind)
		}
		if envelope.FencingToken != 7 {
			t.Fatalf("FencingToken = %d, want 7", envelope.FencingToken)
		}
	}
}

// TestKubernetesLive8859ParityHostileInputs pins the hostile half of the
// fixture directly: a forbidden list marks the generation partial and emits
// in-band warning evidence, an unresolvable owner emits ambiguity evidence
// instead of an invented identity, and a credential-bearing source URI is
// sanitized before emission.
func TestKubernetesLive8859ParityHostileInputs(t *testing.T) {
	t.Parallel()

	source := parity8859LiveSource(t)
	if _, _, err := source.Next(context.Background()); err != nil {
		t.Fatalf("full Next() error = %v", err)
	}
	hostile, ok, err := source.Next(context.Background())
	if err != nil {
		t.Fatalf("hostile Next() error = %v", err)
	}
	if !ok {
		t.Fatal("hostile Next() ok = false, want the parity-hostile scope")
	}
	if hostile.Generation.FreshnessHint != "partial" {
		t.Fatalf("FreshnessHint = %q, want partial", hostile.Generation.FreshnessHint)
	}
	envelopes := drain(t, hostile.Facts)

	reasons := map[string]int{}
	for _, envelope := range envelopesOfKind(envelopes, cloud.KubernetesWarningFactKind) {
		reason, _ := envelope.Payload["reason"].(string)
		reasons[reason]++
	}
	if reasons[WarningForbiddenResource] == 0 {
		t.Fatalf("no %q warning; forbidden list must stay in-band, got %v", WarningForbiddenResource, reasons)
	}
	if reasons[WarningInvalidOwnerReference] == 0 {
		t.Fatalf("no %q warning; unresolvable owner must stay in-band, got %v", WarningInvalidOwnerReference, reasons)
	}

	// sanitizeURL strips userinfo and the token query key but keeps the
	// benign region key: the byte-exact sanitized form pinned below.
	const wantSanitizedURI = "https://api.parity-hostile.example.test/cluster?region=us-east-1"
	for _, envelope := range envelopes {
		if strings.HasPrefix(envelope.FactKind, "kubernetes_live.") {
			// The kubernetes_live envelope seam sanitizes userinfo and
			// secret query keys out of the operator-declared source URI.
			if envelope.SourceRef.SourceURI != wantSanitizedURI {
				t.Fatalf("SourceURI = %q, want sanitized %q", envelope.SourceRef.SourceURI, wantSanitizedURI)
			}
			if message, ok := envelope.Payload["message"].(string); ok {
				if strings.Contains(message, "HOSTILESECRET") || strings.Contains(message, "HOSTILETOKEN") {
					t.Fatalf("credential material reached warning message %q", message)
				}
			}
			continue
		}
		// KNOWN PRE-EXTRACTION GAP (pinned, not approved): the shared
		// posture envelope seam (access/posture newEnvelope) only trims the
		// source URI, so the secrets_iam_coverage_warning fact carries the
		// credential-bearing URI verbatim. The extracted producer must
		// sanitize or drop SourceURI for posture facts; fixing the shared
		// seam belongs to the secrets-IAM lane, not this PREP. See #8859 credential handling.
		if envelope.FactKind == "secrets_iam_coverage_warning" {
			if !strings.Contains(envelope.SourceRef.SourceURI, "HOSTILESECRET") {
				t.Fatalf("posture SourceURI = %q, want the verbatim (unsanitized) pre-extraction bytes", envelope.SourceRef.SourceURI)
			}
		}
	}
}
