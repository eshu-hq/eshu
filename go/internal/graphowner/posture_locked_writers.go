// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"fmt"
)

// Family names identify the owning writer in lock-only error context, mirroring
// family_writers.go's owner-ledger family constants.
const (
	familyRDSPosture             = "rds_posture"
	familyEC2InternetExposure    = "ec2_internet_exposure"
	familyEC2BlockDeviceKMS      = "ec2_block_device_kms_posture"
	familyS3InternetExposure     = "s3_internet_exposure"
	familyEC2InstanceIdentity    = "ec2_instance_identity"
	familyIndirectExposure       = "indirect_exposure"
	familyCloudflareNodeProperty = "cloudflare_node_properties"
)

// RDSPostureLockedWriter wraps the RDS posture CloudResource property writer
// with the #5062 lock-only gate. It satisfies the reducer's
// RDSPostureNodeWriter consumer interface.
type RDSPostureLockedWriter struct {
	gate    *LockOnlyGate
	write   postureNodeWriteFunc
	retract postureNodeRetractFunc
}

// NewRDSPostureLockedWriter gates write (the raw cypher writer's
// WriteRDSPostureNodes method) on gate's per-uid advisory lock. retract (the
// raw writer's RetractRDSPostureNodes method) is forwarded unchanged — see the
// LockOnlyGate doc comment for why retraction is not lock-gated.
func NewRDSPostureLockedWriter(gate *LockOnlyGate, write postureNodeWriteFunc, retract postureNodeRetractFunc) *RDSPostureLockedWriter {
	return &RDSPostureLockedWriter{gate: gate, write: write, retract: retract}
}

// WriteRDSPostureNodes locks the batch's uids, then writes the RDS posture
// rows to the graph while those locks are held.
func (w *RDSPostureLockedWriter) WriteRDSPostureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyRDSPosture, rows, scopeID, generationID, evidenceSource, w.write)
}

// RetractRDSPostureNodes forwards to the underlying writer's retract
// unchanged; see the LockOnlyGate doc comment.
func (w *RDSPostureLockedWriter) RetractRDSPostureNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error {
	return w.retract(ctx, scopeIDs, generationID, evidenceSource)
}

// EC2InternetExposureLockedWriter wraps the EC2 internet-exposure CloudResource
// property writer with the #5062 lock-only gate. It satisfies the reducer's
// EC2InternetExposureNodeWriter consumer interface.
type EC2InternetExposureLockedWriter struct {
	gate    *LockOnlyGate
	write   postureNodeWriteFunc
	retract postureNodeRetractFunc
}

// NewEC2InternetExposureLockedWriter gates write (the raw cypher writer's
// WriteEC2InternetExposureNodes method) on gate's per-uid advisory lock.
// retract is forwarded unchanged; see the LockOnlyGate doc comment.
func NewEC2InternetExposureLockedWriter(gate *LockOnlyGate, write postureNodeWriteFunc, retract postureNodeRetractFunc) *EC2InternetExposureLockedWriter {
	return &EC2InternetExposureLockedWriter{gate: gate, write: write, retract: retract}
}

// WriteEC2InternetExposureNodes locks the batch's uids, then writes the EC2
// internet-exposure rows to the graph while those locks are held.
func (w *EC2InternetExposureLockedWriter) WriteEC2InternetExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyEC2InternetExposure, rows, scopeID, generationID, evidenceSource, w.write)
}

// RetractEC2InternetExposureNodes forwards to the underlying writer's retract
// unchanged; see the LockOnlyGate doc comment.
func (w *EC2InternetExposureLockedWriter) RetractEC2InternetExposureNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error {
	return w.retract(ctx, scopeIDs, generationID, evidenceSource)
}

// EC2BlockDeviceKMSPostureLockedWriter wraps the EC2 block-device KMS posture
// CloudResource property writer with the #5062 lock-only gate. It satisfies the
// reducer's EC2BlockDeviceKMSPostureNodeWriter consumer interface.
type EC2BlockDeviceKMSPostureLockedWriter struct {
	gate    *LockOnlyGate
	write   postureNodeWriteFunc
	retract postureNodeRetractFunc
}

// NewEC2BlockDeviceKMSPostureLockedWriter gates write (the raw cypher writer's
// WriteEC2BlockDeviceKMSPostureNodes method) on gate's per-uid advisory lock.
// retract is forwarded unchanged; see the LockOnlyGate doc comment.
func NewEC2BlockDeviceKMSPostureLockedWriter(gate *LockOnlyGate, write postureNodeWriteFunc, retract postureNodeRetractFunc) *EC2BlockDeviceKMSPostureLockedWriter {
	return &EC2BlockDeviceKMSPostureLockedWriter{gate: gate, write: write, retract: retract}
}

// WriteEC2BlockDeviceKMSPostureNodes locks the batch's uids, then writes the
// EC2 block-device KMS posture rows to the graph while those locks are held.
func (w *EC2BlockDeviceKMSPostureLockedWriter) WriteEC2BlockDeviceKMSPostureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyEC2BlockDeviceKMS, rows, scopeID, generationID, evidenceSource, w.write)
}

// RetractEC2BlockDeviceKMSPostureNodes forwards to the underlying writer's
// retract unchanged; see the LockOnlyGate doc comment.
func (w *EC2BlockDeviceKMSPostureLockedWriter) RetractEC2BlockDeviceKMSPostureNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error {
	return w.retract(ctx, scopeIDs, generationID, evidenceSource)
}

// S3InternetExposureLockedWriter wraps the S3 internet-exposure CloudResource
// property writer with the #5062 lock-only gate. It satisfies the reducer's
// S3InternetExposureNodeWriter consumer interface.
type S3InternetExposureLockedWriter struct {
	gate    *LockOnlyGate
	write   postureNodeWriteFunc
	retract postureNodeRetractFunc
}

// NewS3InternetExposureLockedWriter gates write (the raw cypher writer's
// WriteS3InternetExposureNodes method) on gate's per-uid advisory lock.
// retract is forwarded unchanged; see the LockOnlyGate doc comment.
func NewS3InternetExposureLockedWriter(gate *LockOnlyGate, write postureNodeWriteFunc, retract postureNodeRetractFunc) *S3InternetExposureLockedWriter {
	return &S3InternetExposureLockedWriter{gate: gate, write: write, retract: retract}
}

// WriteS3InternetExposureNodes locks the batch's uids, then writes the S3
// internet-exposure rows to the graph while those locks are held.
func (w *S3InternetExposureLockedWriter) WriteS3InternetExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyS3InternetExposure, rows, scopeID, generationID, evidenceSource, w.write)
}

// RetractS3InternetExposureNodes forwards to the underlying writer's retract
// unchanged; see the LockOnlyGate doc comment.
func (w *S3InternetExposureLockedWriter) RetractS3InternetExposureNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error {
	return w.retract(ctx, scopeIDs, generationID, evidenceSource)
}

// EC2InstanceIdentityLockedWriter wraps the #5448 EC2 instance identity
// CloudResource property writer (ami_id) with the #5062 lock-only gate. It
// satisfies the reducer's EC2InstanceIdentityNodeWriter consumer interface.
//
// Like the four sibling posture/exposure writers above, this writer SETs an
// unconditional, disjoint property on a CloudResource node the #5007 owner
// ledger's EC2InstanceGatedWriter (ec2_instance_node_writer.go, wrapped by
// gated_writer.go's EC2InstanceGatedWriter) also writes to for the SAME EC2
// instance uid. It is not itself a cross-scope contributor racing for
// ownership of the node's identity — every scope observes the same launch AMI
// for the same instance — so LockOnlyGate (not the full owner-ledger Gate) is
// the correct primitive: it serializes this writer's per-uid critical section
// against the owner-ledger gate's per-uid critical section on the identical
// advisory-lock key, avoiding the NornicDB OCC abort-retry churn two
// concurrent same-uid writers would otherwise hit (see the LockOnlyGate doc
// comment for the measured churn and why this is a performance primitive, not
// a data-loss fix — the two writers' SET clauses are already proven disjoint
// by TestEC2InstanceIdentityWriterDisjointFromEC2InstancePostureWriter in
// go/internal/storage/cypher, so there is no property to lose either way).
type EC2InstanceIdentityLockedWriter struct {
	gate    *LockOnlyGate
	write   postureNodeWriteFunc
	retract postureNodeRetractFunc
}

// NewEC2InstanceIdentityLockedWriter gates write (the raw cypher writer's
// WriteEC2InstanceIdentityNodes method) on gate's per-uid advisory lock.
// retract is forwarded unchanged; see the LockOnlyGate doc comment.
func NewEC2InstanceIdentityLockedWriter(gate *LockOnlyGate, write postureNodeWriteFunc, retract postureNodeRetractFunc) *EC2InstanceIdentityLockedWriter {
	return &EC2InstanceIdentityLockedWriter{gate: gate, write: write, retract: retract}
}

// WriteEC2InstanceIdentityNodes locks the batch's uids, then writes the EC2
// instance identity rows to the graph while those locks are held.
func (w *EC2InstanceIdentityLockedWriter) WriteEC2InstanceIdentityNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyEC2InstanceIdentity, rows, scopeID, generationID, evidenceSource, w.write)
}

// RetractEC2InstanceIdentityNodes forwards to the underlying writer's retract
// unchanged; see the LockOnlyGate doc comment.
func (w *EC2InstanceIdentityLockedWriter) RetractEC2InstanceIdentityNodes(ctx context.Context, scopeIDs []string, generationID string, evidenceSource string) error {
	return w.retract(ctx, scopeIDs, generationID, evidenceSource)
}

// IndirectExposureLockedWriter wraps indirect public exposure CloudResource
// node-property writes with LockOnlyGate while forwarding EXPOSED_VIA edge
// writes and generation-scoped or scope-wide retractions directly to the
// underlying Cypher writer. It satisfies internetexposure.IndirectExposureWriter.
type IndirectExposureLockedWriter struct {
	gate              *LockOnlyGate
	writeEdges        postureNodeWriteFunc
	retractEdges      postureNodeRetractFunc
	retractScopeEdges postureNodeRetractFunc
	writeNodes        postureNodeWriteFunc
	retractNodes      postureNodeRetractFunc
	retractScopeNodes postureNodeRetractFunc
}

// NewIndirectExposureLockedWriter constructs a lock-gated indirect-exposure writer.
func NewIndirectExposureLockedWriter(
	gate *LockOnlyGate,
	writeEdges postureNodeWriteFunc,
	retractEdges postureNodeRetractFunc,
	retractScopeEdges postureNodeRetractFunc,
	writeNodes postureNodeWriteFunc,
	retractNodes postureNodeRetractFunc,
	retractScopeNodes postureNodeRetractFunc,
) *IndirectExposureLockedWriter {
	return &IndirectExposureLockedWriter{
		gate:              gate,
		writeEdges:        writeEdges,
		retractEdges:      retractEdges,
		retractScopeEdges: retractScopeEdges,
		writeNodes:        writeNodes,
		retractNodes:      retractNodes,
		retractScopeNodes: retractScopeNodes,
	}
}

// WriteIndirectExposureEdges forwards edge upserts to the underlying writer.
func (w *IndirectExposureLockedWriter) WriteIndirectExposureEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.writeEdges(ctx, rows, scopeID, generationID, evidenceSource)
}

// RetractIndirectExposureEdges forwards prior-generation edge retractions to the underlying writer.
func (w *IndirectExposureLockedWriter) RetractIndirectExposureEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	return w.retractEdges(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractScopeIndirectExposureEdges forwards scope-wide edge retractions to the underlying writer.
func (w *IndirectExposureLockedWriter) RetractScopeIndirectExposureEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	return w.retractScopeEdges(ctx, scopeIDs, generationID, evidenceSource)
}

// WriteIndirectExposureNodes locks the batch uids and writes disjoint indirect_exposure_* node properties.
func (w *IndirectExposureLockedWriter) WriteIndirectExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error {
	return w.gate.write(ctx, familyIndirectExposure, rows, scopeID, generationID, evidenceSource, w.writeNodes)
}

// RetractIndirectExposureNodes forwards prior-generation node property retractions to the underlying writer.
func (w *IndirectExposureLockedWriter) RetractIndirectExposureNodes(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	return w.retractNodes(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractScopeIndirectExposureNodes forwards scope-wide node property retractions to the underlying writer.
func (w *IndirectExposureLockedWriter) RetractScopeIndirectExposureNodes(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	return w.retractScopeNodes(ctx, scopeIDs, generationID, evidenceSource)
}

type cloudflareGraphTarget interface {
	WriteCloudflareNodeProperties(ctx context.Context, nodes []map[string]any, scopeID, generationID, evidenceSource string) error
	WriteCloudflareEdges(ctx context.Context, edges []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractCloudflareEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractStaleCloudflareEdges(ctx context.Context, scopeID, generationID, evidenceSource string) error
}

// CloudflareGraphLockedWriter wraps CloudflareGraphWriter so
// WriteCloudflareNodeProperties serializes under LockOnlyGate's per-uid
// advisory locks against concurrent CloudResource node mutations (#12303).
type CloudflareGraphLockedWriter struct {
	gate   *LockOnlyGate
	target cloudflareGraphTarget
}

// NewCloudflareGraphLockedWriter gates WriteCloudflareNodeProperties on gate's
// per-uid advisory lock while forwarding edge writes and retractions unchanged.
func NewCloudflareGraphLockedWriter(gate *LockOnlyGate, target cloudflareGraphTarget) *CloudflareGraphLockedWriter {
	return &CloudflareGraphLockedWriter{gate: gate, target: target}
}

// WriteCloudflareNodeProperties locks the batch's uids, then updates
// Cloudflare properties on existing :CloudResource nodes while locks are held.
func (w *CloudflareGraphLockedWriter) WriteCloudflareNodeProperties(
	ctx context.Context,
	nodes []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	return w.gate.write(ctx, familyCloudflareNodeProperty, nodes, scopeID, generationID, evidenceSource, w.target.WriteCloudflareNodeProperties)
}

// WriteCloudflareEdges forwards edge writes unchanged.
func (w *CloudflareGraphLockedWriter) WriteCloudflareEdges(
	ctx context.Context,
	edges []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if err := w.target.WriteCloudflareEdges(ctx, edges, scopeID, generationID, evidenceSource); err != nil {
		return fmt.Errorf("graphowner: cloudflare write edges: %w", err)
	}
	return nil
}

// RetractCloudflareEdges forwards scope edge retraction unchanged.
func (w *CloudflareGraphLockedWriter) RetractCloudflareEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if err := w.target.RetractCloudflareEdges(ctx, scopeIDs, generationID, evidenceSource); err != nil {
		return fmt.Errorf("graphowner: cloudflare retract edges: %w", err)
	}
	return nil
}

// RetractStaleCloudflareEdges forwards prior-generation edge retraction unchanged.
func (w *CloudflareGraphLockedWriter) RetractStaleCloudflareEdges(
	ctx context.Context,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if err := w.target.RetractStaleCloudflareEdges(ctx, scopeID, generationID, evidenceSource); err != nil {
		return fmt.Errorf("graphowner: cloudflare retract stale edges: %w", err)
	}
	return nil
}
