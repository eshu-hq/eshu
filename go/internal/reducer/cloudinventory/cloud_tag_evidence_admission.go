// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import (
	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
)

// attachCloudTagEvidence merges tag-evidence fingerprints onto the admitted
// resource that shares each record's cloud_resource_uid. Tag evidence is never
// identity: a record whose uid was not admitted from resource evidence is
// dropped, so tags can never fabricate a canonical resource. Records that fail
// to resolve a uid (ambiguous/unsupported/unresolved) are skipped. When several
// records share a uid, their fingerprint maps merge (later keys win), which is
// deterministic because the loader returns rows in a stable order.
func attachCloudTagEvidence(resources []AdmittedCloudResource, records []CloudTagEvidenceRecord) {
	if len(resources) == 0 || len(records) == 0 {
		return
	}
	byUID := make(map[string]int, len(resources))
	for i := range resources {
		byUID[resources[i].CloudResourceUID] = i
	}
	for _, record := range records {
		if len(record.TagValueFingerprints) == 0 {
			continue
		}
		resolution := cloudinventory.ResolveProviderIdentity(record.Provider, record.RawIdentity)
		if resolution.Outcome != cloudinventory.ResolutionOutcomeAdmitted {
			continue
		}
		idx, ok := byUID[resolution.CloudResourceUID]
		if !ok {
			// No resource fact admitted this identity; tags are not identity.
			continue
		}
		if resources[idx].TagValueFingerprints == nil {
			resources[idx].TagValueFingerprints = make(map[string]string, len(record.TagValueFingerprints))
		}
		for key, marker := range record.TagValueFingerprints {
			resources[idx].TagValueFingerprints[key] = marker
		}
	}
}
