// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

const (
	testAccount = "111111111111"
	testRegion  = "us-east-1"
)

type fakeLookup struct {
	aws         []facts.Envelope
	dns         []k8sstore.DNSRecordCandidate
	gitopsApps  []facts.Envelope
	repos       []facts.Envelope
	instances   []WorkloadInstanceCandidate
	err         error
	lbErr       error // fails LookupAWSLoadBalancers only
	awsKeys     []string
	awsARNs     []string
	lbHosts     []string
	gitopsNames []string
	gitopsReads int
	repoReads   int
}

func (f *fakeLookup) LookupAWSResources(_ context.Context, keys, _ []string) ([]facts.Envelope, error) {
	f.awsKeys = keys
	if f.err != nil {
		return nil, f.err
	}
	// Mirror the store: return only resources one of whose keys was asked for.
	asked := map[string]struct{}{}
	for _, key := range keys {
		asked[key] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.aws {
		for _, key := range envelopeKeys(env) {
			if _, ok := asked[key]; ok {
				out = append(out, env)
				break
			}
		}
	}
	return out, nil
}

func (f *fakeLookup) LookupAWSResourcesByARN(_ context.Context, arns []string) ([]facts.Envelope, error) {
	f.awsARNs = arns
	if f.err != nil {
		return nil, f.err
	}
	asked := map[string]struct{}{}
	for _, arn := range arns {
		asked[arn] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.aws {
		if arn := rowString(env.Payload, "arn"); arn != "" {
			if _, ok := asked[arn]; ok {
				out = append(out, env)
			}
		}
	}
	return out, nil
}

// LookupAWSLoadBalancers mirrors the store: ELBv2 and classic ELB facts with
// an anchor equal to an asked host once both sides are folded by
// k8sstore.NormalizeLoadBalancerHost.
func (f *fakeLookup) LookupAWSLoadBalancers(_ context.Context, hosts []string) ([]facts.Envelope, error) {
	f.lbHosts = hosts
	if f.err != nil {
		return nil, f.err
	}
	if f.lbErr != nil {
		return nil, f.lbErr
	}
	asked := map[string]struct{}{}
	for _, host := range hosts {
		asked[k8sstore.NormalizeLoadBalancerHost(host)] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.aws {
		if kind := rowString(env.Payload, "resource_type"); kind != awsELBv2 && kind != awsELB {
			continue
		}
		for _, anchor := range rowStrings(env.Payload, "correlation_anchors") {
			if _, ok := asked[k8sstore.NormalizeLoadBalancerHost(anchor)]; ok {
				out = append(out, env)
				break
			}
		}
	}
	return out, nil
}

func envelopeKeys(env facts.Envelope) []string {
	keys := []string{rowString(env.Payload, "arn"), rowString(env.Payload, "resource_id")}
	return append(keys, rowStrings(env.Payload, "correlation_anchors")...)
}

func (f *fakeLookup) LookupDNSRecords(context.Context, []string, []string, []string) ([]k8sstore.DNSRecordCandidate, error) {
	return f.dns, f.err
}

func (f *fakeLookup) LookupGitOpsApplications(_ context.Context, names []string) ([]facts.Envelope, error) {
	f.gitopsReads++
	f.gitopsNames = names
	if f.err != nil {
		return nil, f.err
	}
	asked := map[string]struct{}{}
	for _, name := range names {
		asked[name] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.gitopsApps {
		if _, ok := asked[rowString(env.Payload, "name")]; ok {
			out = append(out, env)
		}
	}
	return out, nil
}

func (f *fakeLookup) LookupGitOpsApplicationsByDestinationServers(_ context.Context, servers []string) ([]facts.Envelope, error) {
	if f.err != nil {
		return nil, f.err
	}
	asked := map[string]struct{}{}
	for _, srv := range servers {
		if norm := normalizeServerURL(srv); norm != "" {
			asked[norm] = struct{}{}
		}
	}
	var out []facts.Envelope
	for _, env := range f.gitopsApps {
		srv := normalizeServerURL(rowString(env.Payload, "destination_server"))
		if _, ok := asked[srv]; !ok {
			continue
		}
		if strings.TrimSpace(rowString(env.Payload, "destination_cluster_id")) == "" &&
			strings.TrimSpace(rowString(env.Payload, "destination_name")) == "" {
			continue
		}
		out = append(out, env)
	}
	return out, nil
}

func (f *fakeLookup) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	f.repoReads++
	return f.repos, f.err
}

func (f *fakeLookup) LookupWorkloadInstances(_ context.Context, repoIDs, environments, names []string) ([]WorkloadInstanceCandidate, error) {
	if f.err != nil {
		return nil, f.err
	}
	if len(repoIDs) > 0 && len(environments) == 0 {
		return f.instances, nil
	}
	repoSet := map[string]struct{}{}
	for _, r := range repoIDs {
		repoSet[r] = struct{}{}
	}
	envSet := map[string]struct{}{}
	for _, e := range environments {
		envSet[strings.ToLower(strings.TrimSpace(e))] = struct{}{}
	}
	nameSet := map[string]struct{}{}
	for _, n := range names {
		nameSet[n] = struct{}{}
	}
	var out []WorkloadInstanceCandidate
	for _, c := range f.instances {
		if _, ok := repoSet[c.RepoID]; ok {
			out = append(out, c)
			continue
		}
		if len(envSet) > 0 && len(nameSet) > 0 {
			if _, ok := nameSet[c.Name]; !ok {
				continue
			}
			if _, ok := envSet[strings.ToLower(strings.TrimSpace(c.Environment))]; !ok {
				continue
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func awsResource(account, region, resourceType, resourceID, arn string, anchors ...string) facts.Envelope {
	payload := map[string]any{
		"account_id": account, "region": region, "resource_type": resourceType, "resource_id": resourceID,
		"correlation_anchors": anchors,
	}
	if arn != "" {
		payload["arn"] = arn
	}
	return facts.Envelope{
		FactID: "f-" + resourceID + "-" + account + region, ScopeID: "aws:" + account + ":" + region,
		GenerationID: "g", FactKind: cloud.AWSResourceFactKind, SchemaVersion: cloud.AWSResourceSchemaVersion,
		ObservedAt: time.Unix(0, 0).UTC(), Payload: payload,
	}
}

func uidOf(account, region, resourceType, resourceID string) string {
	return payloadcore.CloudResourceUID(account, region, resourceType, resourceID)
}

func k8sNode(uid, instanceID, region string) map[string]any {
	return map[string]any{"uid": uid, "cluster_id": "c1", "instance_id": optionalString(instanceID), "region": optionalString(region)}
}

func snapshotWith(nodes map[string][]map[string]any) Snapshot {
	return Snapshot{Nodes: nodes, Bridge: BridgeInputs{NamespaceEnvironments: map[ClusterNamespace]string{}}}
}

func resolve(t *testing.T, lookup CrossScopeLookup, snapshot Snapshot) Bridges {
	t.Helper()
	got, err := ResolveBridges(t.Context(), lookup, snapshot)
	if err != nil {
		t.Fatalf("ResolveBridges() error = %v", err)
	}
	return got
}

type wantBridge struct{ relType, source, targetKey, method string }

func assertBridges(t *testing.T, got Bridges, want ...wantBridge) {
	t.Helper()
	if len(got.Rows) != len(want) {
		t.Fatalf("bridges = %v, want %d rows %v", got.Rows, len(want), want)
	}
	for i, w := range want {
		row := got.Rows[i]
		if rowString(row, "relationship_type") != w.relType || rowString(row, "source_uid") != w.source ||
			rowString(row, "target_key") != w.targetKey || rowString(row, "resolution_method") != w.method {
			t.Errorf("bridge[%d] = %v, want %+v", i, row, w)
		}
	}
}

func TestEC2NodeBridgeRequiresExactlyOneInstanceInTheNodeRegion(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
		awsResource(testAccount, testRegion, awsEC2Instance, "i-dup", "", "i-dup"),
		awsResource("222222222222", testRegion, awsEC2Instance, "i-dup", "", "i-dup"),
		awsResource(testAccount, "eu-west-1", awsEC2Instance, "i-other-region", "", "i-other-region"),
	}}
	got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{nodeLabel: {
		k8sNode("n-match", "i-1", testRegion),
		k8sNode("n-ambiguous", "i-dup", ""),
		k8sNode("n-missing", "i-none", ""),
		k8sNode("n-region-mismatch", "i-other-region", testRegion),
		k8sNode("n-not-aws", "", ""),
	}}))
	assertBridges(t, got, wantBridge{relBackedBy, "n-match", uidOf(testAccount, testRegion, awsEC2Instance, "i-1"), resolutionEC2InstanceID})
	if got.Skipped[skipAmbiguous] != 1 || got.Skipped[skipUnresolved] != 2 {
		t.Errorf("skipped = %v, want 1 ambiguous and 2 unresolved", got.Skipped)
	}
	if got.Sources[nodeLabel] == nil || len(got.Sources[nodeLabel]) != 5 {
		t.Errorf("sources = %v, want every observed node for the desired-set retract", got.Sources)
	}
}

func TestPVCBridgeGatesVolumeKindOnTheCSIDriver(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
		awsResource(testAccount, testRegion, awsEBSVolume, "vol-1", "", "vol-1"),
		awsResource(testAccount, testRegion, awsEFSFileSystem, "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-1",
			"arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-1", "fs-1"),
		awsResource("222222222222", testRegion, awsEBSVolume, "vol-foreign", "", "vol-foreign"),
	}}
	pvc := func(uid, driver, handle string) map[string]any {
		return map[string]any{"uid": uid, "cluster_id": "c1", "csi_driver": driver, "csi_volume_handle": handle}
	}
	got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{
		nodeLabel: {k8sNode("n1", "i-1", testRegion)},
		pvcLabel: {
			pvc("p-ebs", ebsCSIDriver, "vol-1"),
			pvc("p-efs-ap", efsCSIDriver, "fs-1::fsap-0abc"),
			pvc("p-wrong-driver", efsCSIDriver, "vol-1"),
			pvc("p-out-of-scope", ebsCSIDriver, "vol-foreign"),
		},
	}))
	efsUID := uidOf(testAccount, testRegion, awsEFSFileSystem, "arn:aws:elasticfilesystem:us-east-1:111111111111:file-system/fs-1")
	assertBridges(t, got,
		wantBridge{relBackedBy, "n1", uidOf(testAccount, testRegion, awsEC2Instance, "i-1"), resolutionEC2InstanceID},
		wantBridge{relBackedBy, "p-ebs", uidOf(testAccount, testRegion, awsEBSVolume, "vol-1"), resolutionEBSVolumeHandle},
		wantBridge{relBackedBy, "p-efs-ap", efsUID, resolutionEFSVolumeHandle},
	)
	if got.Skipped[skipUnresolved] != 1 {
		t.Errorf("skipped = %v, want the out-of-cluster-account volume unresolved", got.Skipped)
	}
}

func TestLoadBalancerBridgeNormalizesHostnamesAndFailsClosedOnTwoBalancers(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsELBv2, "arn:lb/1", "arn:lb/1", "arn:lb/1", "lb1", "k8s-app-1.us-east-1.elb.amazonaws.com"),
		awsResource(testAccount, testRegion, awsELBv2, "arn:lb/2", "arn:lb/2", "arn:lb/2", "lb2", "shared.elb.amazonaws.com"),
		awsResource(testAccount, testRegion, awsELB, "arn:lb/3", "arn:lb/3", "arn:lb/3", "lb3", "shared.elb.amazonaws.com"),
	}}
	got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{
		ingressLabel: {
			{"uid": "ing-1", "cluster_id": "c1", "load_balancer_hostnames": []string{"dualstack.k8s-app-1.us-east-1.elb.amazonaws.com."}},
			{"uid": "ing-2", "cluster_id": "c1", "load_balancer_hostnames": []string{"k8s-app-1.us-east-1.elb.amazonaws.com"}},
		},
		serviceLabel: {{"uid": "svc-1", "cluster_id": "c1", "load_balancer_hostnames": []string{"shared.elb.amazonaws.com"}}},
	}))
	lb1 := uidOf(testAccount, testRegion, awsELBv2, "arn:lb/1")
	// A shared ALB legitimately exposes both ingresses; the target side is
	// what must be unique.
	assertBridges(t, got,
		wantBridge{relExposedVia, "ing-1", lb1, resolutionLoadBalancerHost},
		wantBridge{relExposedVia, "ing-2", lb1, resolutionLoadBalancerHost},
	)
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("skipped = %v, want the two-balancer hostname ambiguous", got.Skipped)
	}
}

// TestLoadBalancerBridgeMatchesMixedCaseAWSDNSName is the #12231 regression:
// the ELB scanners store the case-preserving AWS DNSName as a correlation
// anchor, while Kubernetes reports lowercase hosts, sometimes with Route 53's
// dualstack. prefix and a trailing dot. Every form must reach the one ALB.
func TestLoadBalancerBridgeMatchesMixedCaseAWSDNSName(t *testing.T) {
	t.Parallel()
	albARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/MyApp-ALB/12345"
	clbARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/Legacy-CLB"
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsELBv2, albARN, albARN, albARN, "MyApp-ALB", "MyApp-ALB-12345.us-east-1.elb.amazonaws.com"),
		awsResource(testAccount, testRegion, awsELB, clbARN, clbARN, clbARN, "Legacy-CLB", "Legacy-CLB-678.us-east-1.elb.amazonaws.com"),
	}}
	got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{
		ingressLabel: {
			{"uid": "ing-dualstack", "cluster_id": "c1", "load_balancer_hostnames": []string{"dualstack.myapp-alb-12345.us-east-1.elb.amazonaws.com."}},
			{"uid": "ing-lower", "cluster_id": "c1", "load_balancer_hostnames": []string{"myapp-alb-12345.us-east-1.elb.amazonaws.com"}},
		},
		serviceLabel: {{"uid": "svc-clb", "cluster_id": "c1", "load_balancer_hostnames": []string{"legacy-clb-678.us-east-1.elb.amazonaws.com."}}},
	}))
	alb, clb := uidOf(testAccount, testRegion, awsELBv2, albARN), uidOf(testAccount, testRegion, awsELB, clbARN)
	assertBridges(t, got,
		wantBridge{relExposedVia, "ing-dualstack", alb, resolutionLoadBalancerHost},
		wantBridge{relExposedVia, "ing-lower", alb, resolutionLoadBalancerHost},
		wantBridge{relExposedVia, "svc-clb", clb, resolutionLoadBalancerHost},
	)
	if key := rowString(got.Rows[0], "match_key"); key != "myapp-alb-12345.us-east-1.elb.amazonaws.com" {
		t.Errorf("match_key = %q, want the normalized host", key)
	}
}

func secretFixture(provider string, keys ...string) map[string]any {
	row := map[string]any{"uid": "es-" + provider, "cluster_id": "c1", "remote_keys": keys}
	row["provider"] = optionalString(provider)
	return row
}

func TestExternalSecretBridgeFollowsTheProviderRuling(t *testing.T) {
	t.Parallel()
	smARN := "arn:aws:secretsmanager:us-east-1:111111111111:secret:prod/db-AbCdEf"
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
		awsResource(testAccount, testRegion, awsSecretsManager, smARN, smARN, smARN, "prod/db"),
		awsResource(testAccount, testRegion, awsSSMParameter, "/prod/api", "arn:aws:ssm:us-east-1:111111111111:parameter/prod/api",
			"arn:aws:ssm:us-east-1:111111111111:parameter/prod/api", "/prod/api"),
		awsResource(testAccount, testRegion, awsSecretsManager, "arn:sm/shared", "arn:sm/shared", "arn:sm/shared", "shared"),
		awsResource(testAccount, testRegion, awsSSMParameter, "shared", "arn:ssm/shared", "arn:ssm/shared", "shared"),
	}}
	nodes := map[string][]map[string]any{
		nodeLabel: {k8sNode("n1", "i-1", testRegion)},
		externalSecretLabel: {
			secretFixture("aws", "prod/db", "prod/api", "shared"),
			secretFixture("", "prod/db", smARN),
			secretFixture("vault", smARN),
		},
	}
	got := resolve(t, lookup, snapshotWith(nodes))
	smUID := uidOf(testAccount, testRegion, awsSecretsManager, smARN)
	ssmUID := uidOf(testAccount, testRegion, awsSSMParameter, "/prod/api")
	assertBridges(t, got,
		wantBridge{relBackedBy, "n1", uidOf(testAccount, testRegion, awsEC2Instance, "i-1"), resolutionEC2InstanceID},
		// Empty provider (ESO): the exact ARN binds, the bare name does not.
		wantBridge{relReadsRemoteSecret, "es-", smUID, resolutionExternalSecretKey},
		// aws provider: name match, SSM leading-slash normalized.
		wantBridge{relReadsRemoteSecret, "es-aws", ssmUID, resolutionExternalSecretKey},
		wantBridge{relReadsRemoteSecret, "es-aws", smUID, resolutionExternalSecretKey},
	)
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("skipped = %v, want the name shared across Secrets Manager and SSM ambiguous", got.Skipped)
	}
}

func TestExternalSecretBridgeNeedsAKnownClusterScope(t *testing.T) {
	t.Parallel()
	smARN := "arn:aws:secretsmanager:us-east-1:111111111111:secret:prod/db-AbCdEf"
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
		awsResource("222222222222", testRegion, awsEC2Instance, "i-2", "", "i-2"),
		awsResource(testAccount, testRegion, awsSecretsManager, smARN, smARN, smARN),
	}}
	for name, nodes := range map[string][]map[string]any{
		"no matched node":           {k8sNode("n0", "i-none", "")},
		"nodes in two AWS accounts": {k8sNode("n1", "i-1", ""), k8sNode("n2", "i-2", "")},
	} {
		got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{
			nodeLabel:           nodes,
			externalSecretLabel: {secretFixture("", smARN)},
		}))
		for _, row := range got.Rows {
			if rowString(row, "relationship_type") == relReadsRemoteSecret {
				t.Errorf("%s: wrote %v without a unique cluster AWS scope", name, row)
			}
		}
		if got.Skipped[bridgeSkipClusterScopeUnknown] != 1 {
			t.Errorf("%s: skipped = %v, want cluster_scope_unknown", name, got.Skipped)
		}
	}
}

func TestLookupErrorFailsBeforeAnyBridge(t *testing.T) {
	t.Parallel()
	cause := errors.New("db down")
	_, err := ResolveBridges(t.Context(), &fakeLookup{err: cause}, snapshotWith(map[string][]map[string]any{
		nodeLabel: {k8sNode("n1", "i-1", "")},
	}))
	if !errors.Is(err, cause) {
		t.Fatalf("ResolveBridges() error = %v, want wrapped lookup cause", err)
	}
}

func TestNoCandidatesSkipsEveryLookup(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{err: errors.New("must not be called")}
	got, err := ResolveBridges(t.Context(), lookup, snapshotWith(map[string][]map[string]any{
		secretLabel: {{"uid": "s1", "cluster_id": "c1"}},
	}))
	if err != nil || len(got.Rows) != 0 || lookup.repoReads != 0 {
		t.Fatalf("ResolveBridges() = %v, %v, repo reads %d; want no lookups", got, err, lookup.repoReads)
	}
}
