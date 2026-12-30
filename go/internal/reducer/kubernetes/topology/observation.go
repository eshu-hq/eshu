// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// One generation can carry two facts for one object (a re-observation or a
// duplicate delivery). Every per-object value the builder keeps follows the
// same rule: the latest observation by orderKey wins, so the snapshot never
// depends on load order.

// pvRecord is the latest observation of one PersistentVolume object.
type pvRecord struct {
	name     string
	info     pvInfo
	orderKey string
}

// keyedNamespaceEnv is the latest observation of one namespace; an empty env
// means that observation bound no environment.
type keyedNamespaceEnv struct {
	env      string
	orderKey string
}

// keyedWorkload is the latest observation of one pod-template object.
type keyedWorkload struct {
	refs     workloadRefs
	orderKey string
}

// keyedGitOpsApp is the latest observation of one GitOps application object.
// excluded marks ApplicationSets and unrendered template specs so they never
// materialize as KubernetesGitOpsApplication nodes, even if an older fact for
// the same uid was concrete.
type keyedGitOpsApp struct {
	row      map[string]any
	argo     *ArgoApplicationIdentity
	excluded bool
	orderKey string
}

// orderKey ranks two facts for one object: the later observation wins, with
// the fact id as the tie-break, so the result never depends on load order.
func orderKey(env facts.Envelope) string {
	return env.ObservedAt.UTC().Format("2006-01-02T15:04:05.000000000Z") + "\x00" + env.FactID
}

// putNode records one node row and returns its uid, or "" for a blank
// object_id, and whether this fact is now the kept observation. Two facts for
// one uid keep the latest observation by orderKey. Callers update the
// per-object auxiliary maps only when kept is true, so a losing older fact
// never overwrites the winner's references.
func (b *builder) putNode(env facts.Envelope, label string, c common, extra map[string]any) (string, bool) {
	uid := strings.TrimSpace(c.objectID)
	if uid == "" {
		return "", false
	}
	row := map[string]any{
		"uid":            uid,
		"cluster_id":     deref(c.cluster),
		"namespace":      deref(c.namespace),
		"name":           deref(c.name),
		"object_uid":     optional(c.objectUID),
		"source_fact_id": env.FactID,
	}
	for key, value := range extra {
		row[key] = value
	}
	key := orderKey(env)
	if b.nodes[label] == nil {
		b.nodes[label] = map[string]nodeRow{}
	}
	if prior, ok := b.nodes[label][uid]; ok && prior.orderKey >= key {
		return uid, false
	}
	b.nodes[label][uid] = nodeRow{row: row, orderKey: key}
	return uid, true
}

func (b *builder) addPV(env facts.Envelope) error {
	pv, err := schemadecode.DecodeKubernetesLivePersistentVolume(env)
	if err != nil {
		return err
	}
	name := deref(pv.Name)
	if name == "" {
		return nil
	}
	// Facts for one PV object_id are observations of one volume: the latest
	// wins. A blank object_id cannot be matched to another observation, so it
	// stays its own volume under its fact id.
	id := strings.TrimSpace(pv.ObjectID)
	if id == "" {
		id = "\x00fact:" + env.FactID
	}
	key := orderKey(env)
	if prior, ok := b.pvSeen[id]; ok && prior.orderKey >= key {
		return nil
	}
	b.pvSeen[id] = pvRecord{name: name, info: pvInfo{deref(pv.CSIDriver), deref(pv.CSIVolumeHandle)}, orderKey: key}
	return nil
}

// finish folds the latest observation of each pod template, namespace, and
// PersistentVolume into the maps the resolvers read. Sorted keys keep the
// pvByName slices independent of map iteration order.
func (b *builder) finish() {
	for uid, seen := range b.workloadSeen {
		b.workloads[uid] = seen.refs
	}
	for key, seen := range b.namespaceSeen {
		if seen.env == "" {
			continue
		}
		if b.namespaceEnvs == nil {
			b.namespaceEnvs = map[nsName]string{}
		}
		b.namespaceEnvs[key] = seen.env
	}
	for _, id := range slices.Sorted(maps.Keys(b.pvSeen)) {
		pv := b.pvSeen[id]
		b.pvByName[pv.name] = append(b.pvByName[pv.name], pv.info)
	}
	for _, uid := range slices.Sorted(maps.Keys(b.gitOpsSeen)) {
		seen := b.gitOpsSeen[uid]
		if seen.excluded {
			continue
		}
		if b.nodes[gitOpsApplicationLabel] == nil {
			b.nodes[gitOpsApplicationLabel] = map[string]nodeRow{}
		}
		b.nodes[gitOpsApplicationLabel][uid] = nodeRow{row: seen.row, orderKey: seen.orderKey}
		if seen.argo != nil {
			b.argoApps[uid] = *seen.argo
		}
	}
}

// fillPVCVolumes copies the CSI driver and volume handle of the bound
// PersistentVolume onto each claim. A PV name claimed by two distinct PV
// objects is ambiguous, so the claim keeps nil CSI fields.
func (b *builder) fillPVCVolumes() {
	for uid, entry := range b.nodes[pvcLabel] {
		volume, _ := entry.row["volume_name"].(string)
		pvs := b.pvByName[volume]
		entry.row["csi_driver"], entry.row["csi_volume_handle"] = nil, nil
		if len(pvs) == 1 {
			entry.row["csi_driver"] = optionalString(pvs[0].driver)
			entry.row["csi_volume_handle"] = optionalString(pvs[0].handle)
		}
		b.nodes[pvcLabel][uid] = entry
	}
}
