// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schema

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factdecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
)

// kubernetesLiveObjectDecoders maps every issue #12230 kubernetes_live object
// kind to a closure over its typed reducer decode seam, so the table tests
// below prove each seam exists, decodes a minimal payload, and classifies a
// missing object_id as a quarantinable input_invalid failure.
var kubernetesLiveObjectDecoders = map[string]func(facts.Envelope) (string, error){
	cloud.KubernetesServiceFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveService(e)
		return v.ObjectID, err
	},
	cloud.KubernetesIngressFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveIngress(e)
		return v.ObjectID, err
	},
	cloud.KubernetesNodeFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveNode(e)
		return v.ObjectID, err
	},
	cloud.KubernetesPersistentVolumeClaimFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLivePersistentVolumeClaim(e)
		return v.ObjectID, err
	},
	cloud.KubernetesPersistentVolumeFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLivePersistentVolume(e)
		return v.ObjectID, err
	},
	cloud.KubernetesConfigMapMetadataFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveConfigMapMetadata(e)
		return v.ObjectID, err
	},
	cloud.KubernetesSecretMetadataFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveSecretMetadata(e)
		return v.ObjectID, err
	},
	cloud.KubernetesNetworkPolicyFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveNetworkPolicy(e)
		return v.ObjectID, err
	},
	cloud.KubernetesHPAFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveHPA(e)
		return v.ObjectID, err
	},
	cloud.KubernetesPDBFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLivePDB(e)
		return v.ObjectID, err
	},
	cloud.KubernetesExternalSecretFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveExternalSecret(e)
		return v.ObjectID, err
	},
	cloud.KubernetesGatewayRouteFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveGatewayRoute(e)
		return v.ObjectID, err
	},
	cloud.KubernetesGitOpsApplicationFactKind: func(e facts.Envelope) (string, error) {
		v, err := DecodeKubernetesLiveGitOpsApplication(e)
		return v.ObjectID, err
	},
}

func kubernetesLiveObjectEnvelope(kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{FactID: "fact-" + kind, FactKind: kind, SchemaVersion: "1.0.0", Payload: payload}
}

func TestDecodeKubernetesLiveObjectSeamsCoverEveryNewKind(t *testing.T) {
	t.Parallel()
	if got, want := len(kubernetesLiveObjectDecoders), 13; got != want {
		t.Fatalf("decoder table covers %d kinds, want %d", got, want)
	}
	for kind, decode := range kubernetesLiveObjectDecoders {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			payload := map[string]any{"object_id": "obj-1", "cluster_id": "c1"}
			if kind == cloud.KubernetesSecretMetadataFactKind {
				payload["observation_source"] = "live_metadata"
			}
			objectID, err := decode(kubernetesLiveObjectEnvelope(kind, payload))
			if err != nil {
				t.Fatalf("decode %s: %v", kind, err)
			}
			if objectID != "obj-1" {
				t.Fatalf("decode %s object_id = %q, want obj-1", kind, objectID)
			}
		})
	}
}

func TestDecodeKubernetesLiveObjectSeamsQuarantineMissingObjectID(t *testing.T) {
	t.Parallel()
	for kind, decode := range kubernetesLiveObjectDecoders {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			payload := map[string]any{"cluster_id": "c1"}
			if kind == cloud.KubernetesSecretMetadataFactKind {
				payload["observation_source"] = "live_metadata"
			}
			env := kubernetesLiveObjectEnvelope(kind, payload)
			_, err := decode(env)
			if err == nil {
				t.Fatalf("decode %s without object_id: want error", kind)
			}
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil || !isQuarantine {
				t.Fatalf("decode %s without object_id: quarantine=%v fatal=%v, want quarantinable", kind, isQuarantine, fatal)
			}
			if q.Field != "object_id" {
				t.Fatalf("decode %s quarantine field = %q, want object_id", kind, q.Field)
			}
		})
	}
}

// TestDecodeKubernetesLiveSecretMetadataDefaultDeniesObservationSource proves
// the reducer never trusts an observation_source outside the closed
// {inferred_ref, live_metadata} enum: the SDK decoder admits any string, so
// the reducer seam must quarantine unknown, empty, and case-variant values as
// input_invalid instead of treating them as live metadata (Wave 0 DERIVED
// constraint 2 of eshu-hq/eshu#12233).
func TestDecodeKubernetesLiveSecretMetadataDefaultDeniesObservationSource(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		value   any
		present bool
		wantOK  bool
	}{
		{name: "inferred_ref", value: "inferred_ref", present: true, wantOK: true},
		{name: "live_metadata", value: "live_metadata", present: true, wantOK: true},
		{name: "unknown", value: "kubectl_get", present: true},
		{name: "empty", value: "", present: true},
		{name: "case_variant", value: "Live_Metadata", present: true},
		{name: "padded", value: " live_metadata ", present: true},
		{name: "missing", present: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload := map[string]any{"object_id": "secret-1"}
			if tc.present {
				payload["observation_source"] = tc.value
			}
			env := kubernetesLiveObjectEnvelope(cloud.KubernetesSecretMetadataFactKind, payload)
			secret, err := DecodeKubernetesLiveSecretMetadata(env)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("decode observation_source %q: %v", tc.value, err)
				}
				if secret.ObservationSource != tc.value {
					t.Fatalf("observation_source = %q, want %q", secret.ObservationSource, tc.value)
				}
				return
			}
			if err == nil {
				t.Fatalf("decode observation_source %v: want input_invalid error", tc.value)
			}
			var decodeErr *factschema.DecodeError
			if !errors.As(err, &decodeErr) || decodeErr.Classification != factschema.ClassificationInputInvalid {
				t.Fatalf("decode observation_source %v error = %v, want input_invalid DecodeError", tc.value, err)
			}
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil || !isQuarantine || q.Field != "observation_source" {
				t.Fatalf("partition = (%+v, %v, %v), want quarantined on observation_source", q, isQuarantine, fatal)
			}
		})
	}
}
