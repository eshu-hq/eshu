// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// Label keys the anchor reads. GCP label keys cannot hold ':' or '.', so the
// AWS eshu:workload tag is eshu-workload here.
const (
	LabelWorkload    = "eshu-workload"
	LabelEnvironment = "eshu-environment"
)

// Skip reasons. The first four are the AWS extractor's own reasons, so one
// tally counts both providers.
const (
	SkipMissingWorkloadAnchor   = "missing_workload_anchor"
	SkipAmbiguousAnchor         = "ambiguous_anchor"
	SkipMissingResource         = "missing_cloud_resource_identity"
	SkipMissingEnvironment      = "missing_environment"
	SkipAnchorRedactedOrInvalid = "anchor_redacted_or_invalid"
)

// labelValue is the GCP label value grammar the anchor accepts. It also
// rejects a collector redaction marker, which is never a plain label value.
var labelValue = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// shapeError is a malformed labels attribute. It satisfies the factdecode
// attribute-shape contract, so the fact quarantines as input_invalid.
type shapeError struct{ field string }

func (e shapeError) Error() string {
	return fmt.Sprintf("gcp_cloud_resource %s has the wrong shape", e.field)
}
func (e shapeError) AttributeShapeField() string { return e.field }

type candidate struct {
	env         facts.Envelope
	workload    string
	environment string
}

// ExtractRows builds canonical USES edge rows from gcp_cloud_resource facts
// whose labels name exactly one workload and one environment. Facts are
// grouped by CloudResource uid; a uid whose facts name more than one workload
// or environment is ambiguous and writes nothing. The row shape is the AWS
// extractor's, with relationship_basis gcp_resource_label_anchor and no
// workload_repository_id.
func ExtractRows(envelopes []facts.Envelope) ([]map[string]any, map[string]int, []factdecode.QuarantinedFact, error) {
	skipped := map[string]int{}
	var quarantined []factdecode.QuarantinedFact
	groups := map[string][]candidate{}
	for _, env := range envelopes {
		if env.FactKind != cloud.GCPCloudResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeGCPCloudResource(env)
		if err != nil {
			q, isQuarantine, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, nil, fatal
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}
		labels, err := decodeLabels(resource.Attributes["labels"])
		if err != nil {
			quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, err))
			continue
		}
		if resource.FullResourceName == "" || resource.AssetType == "" {
			skipped[SkipMissingResource]++
			continue
		}
		workload, environment := strings.TrimSpace(labels[LabelWorkload]), strings.TrimSpace(labels[LabelEnvironment])
		switch {
		case workload == "":
			skipped[SkipMissingWorkloadAnchor]++
			continue
		case environment == "":
			skipped[SkipMissingEnvironment]++
			continue
		case !labelValue.MatchString(workload) || !labelValue.MatchString(environment):
			skipped[SkipAnchorRedactedOrInvalid]++
			continue
		}
		uid := cloudjoin.CloudResourceUID(deref(resource.ProjectID), deref(resource.Location), resource.AssetType, resource.FullResourceName)
		groups[uid] = append(groups[uid], candidate{env: env, workload: workload, environment: environment})
	}
	rows := make([]map[string]any, 0, len(groups))
	for uid, group := range groups {
		sort.Slice(group, func(i, j int) bool { return group[i].env.FactID < group[j].env.FactID })
		if !agree(group) {
			skipped[SkipAmbiguousAnchor]++
			continue
		}
		first := group[0]
		rows = append(rows, map[string]any{
			"workload_id":           workloadid.WorkloadHandlePrefix + first.workload,
			"cloud_resource_uid":    uid,
			"relationship_type":     string(edgetype.Uses),
			"resolution_mode":       "explicit_workload_anchor",
			"environment":           first.environment,
			"relationship_basis":    "gcp_resource_label_anchor",
			"service_anchor_source": "label:" + LabelWorkload,
			"service_anchor_reason": "explicit_workload_label",
			"source_fact_id":        first.env.FactID,
			"stable_fact_key":       first.env.StableFactKey,
			"source_system":         first.env.SourceRef.SourceSystem,
			"source_record_id":      first.env.SourceRef.SourceRecordID,
			"collector_kind":        first.env.CollectorKind,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rowKey(rows[i]) < rowKey(rows[j])
	})
	if len(rows) == 0 {
		rows = nil
	}
	return rows, skipped, quarantined, nil
}

// decodeLabels reads the labels attribute as a string map. Absent is empty;
// any other shape is malformed.
func decodeLabels(raw any) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, shapeError{field: "labels"}
	}
	out := make(map[string]string, len(object))
	for key, value := range object {
		text, ok := value.(string)
		if !ok {
			return nil, shapeError{field: "labels." + key}
		}
		out[key] = text
	}
	return out, nil
}

func agree(group []candidate) bool {
	for _, c := range group[1:] {
		if c.workload != group[0].workload || c.environment != group[0].environment {
			return false
		}
	}
	return true
}

func rowKey(row map[string]any) string {
	return fmt.Sprint(row["workload_id"], "@", row["environment"], "->", row["cloud_resource_uid"])
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
