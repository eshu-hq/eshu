// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
)

func (b *builder) addPlatformResource(env facts.Envelope) error {
	pr, err := objects.DecodePlatformResource(env)
	if err != nil {
		return err
	}
	if pr.Family != objects.PlatformFamilyCrossplane {
		return nil
	}
	kind, err := objects.ResolvePlatformResourceKind(pr.Family, pr.GroupVersionResource, pr.Kind)
	if err != nil {
		return err
	}
	group, version, resource, _ := objects.ParsePlatformGVR(pr.GroupVersionResource)
	apiVersion := group + "/" + version

	var readyStatus, syncedStatus any
	for _, cond := range pr.Conditions {
		switch deref(cond.Type) {
		case "Ready":
			if readyStatus == nil {
				readyStatus = optional(cond.Status)
			}
		case "Synced":
			if syncedStatus == nil {
				syncedStatus = optional(cond.Status)
			}
		}
	}

	var packageRef, providerRefName, credSecretName, claimRefName, compositeRefName any
	if pr.Crossplane != nil {
		if pr.Crossplane.PackageRef != nil {
			packageRef = optionalString(objects.StripPackageRefCredentials(*pr.Crossplane.PackageRef))
		}
		providerRefName = optional(pr.Crossplane.ProviderRefName)
		credSecretName = optional(pr.Crossplane.CredentialSecretName)
		claimRefName = optional(pr.Crossplane.ClaimRefName)
		compositeRefName = optional(pr.Crossplane.CompositeRefName)
	}

	uid, kept := b.putNode(env, crossplaneResourceLabel, common{pr.ObjectID, pr.ClusterID, pr.Namespace, pr.Name, pr.UID}, map[string]any{
		"kind":                   kind,
		"api_version":            apiVersion,
		"group_version_resource": pr.GroupVersionResource,
		"package_ref":            packageRef,
		"provider_ref_name":      providerRefName,
		"credential_secret_name": credSecretName,
		"claim_ref_name":         claimRefName,
		"composite_ref_name":     compositeRefName,
		"ready_status":           readyStatus,
		"synced_status":          syncedStatus,
	})
	if !kept {
		return nil
	}
	b.crossplaneResources[uid] = CrossplaneResourceIdentity{
		UID:                uid,
		ClusterID:          deref(pr.ClusterID),
		Group:              group,
		Resource:           resource,
		CorrelationAnchors: sortedUnique(pr.CorrelationAnchors),
	}
	return nil
}
