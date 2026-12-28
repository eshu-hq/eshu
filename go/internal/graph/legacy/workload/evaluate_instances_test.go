// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"strings"
	"testing"
)

func legacyInst(name, repo, env, workloadID string) InstanceRef {
	return InstanceRef{
		ID:          "workload-instance:" + name + ":" + env,
		Name:        name,
		RepoID:      repo,
		Environment: env,
		WorkloadID:  workloadID,
	}
}

func instOfWorkload(wID string) Relationship {
	return Relationship{Type: "INSTANCE_OF", Outgoing: true, OtherID: wID, OtherLabels: []string{"Workload"}}
}

func incomingInstOf(instID string) Relationship {
	return Relationship{Type: "INSTANCE_OF", Outgoing: false, OtherID: instID, OtherLabels: []string{"WorkloadInstance"}}
}

func deploySourceRepo(repoID string) Relationship {
	return Relationship{Type: "DEPLOYMENT_SOURCE", Outgoing: true, OtherID: repoID, OtherLabels: []string{"Repository"}}
}

func runsOnPlatform(platID string) Relationship {
	return Relationship{Type: "RUNS_ON", Outgoing: true, OtherID: platID, OtherLabels: []string{"Platform"}}
}

func supersededBase(c Candidate, envs ...string) Facts {
	twinW := TwinID(c.RepoID, c.Name)
	trimmedRepo := strings.TrimSpace(c.RepoID)
	facts := Facts{
		Candidates:            []Candidate{c},
		EdgeInstances:         map[string]bool{c.ID: true},
		PropInstances:         map[string]bool{c.ID: true},
		Twins:                 map[string][]string{twinW: {trimmedRepo}},
		Relationships:         map[string][]Relationship{c.ID: {definesFromRepo(trimmedRepo)}},
		Instances:             map[string][]InstanceRef{},
		InstanceTwins:         map[string][]InstanceTwin{},
		InstanceRelationships: map[string][]Relationship{},
	}
	for _, env := range envs {
		inst := legacyInst(c.Name, c.RepoID, env, c.ID)
		ciID := TwinInstanceID(c.RepoID, c.Name, env)
		facts.Instances[c.ID] = append(facts.Instances[c.ID], inst)
		facts.InstanceTwins[ciID] = []InstanceTwin{{ID: ciID, WorkloadID: twinW, RepoID: trimmedRepo}}
		facts.InstanceRelationships[inst.ID] = []Relationship{
			instOfWorkload(c.ID),
			deploySourceRepo(trimmedRepo),
			runsOnPlatform("platform:eks-prod"),
		}
		facts.Relationships[c.ID] = append(facts.Relationships[c.ID], incomingInstOf(inst.ID))
	}
	return facts
}

func TestIsLegacyInstanceID(t *testing.T) {
	cases := []struct {
		id, name, env string
		want          bool
	}{
		{"workload-instance:svc:prod", "svc", "prod", true},
		{"workload-instance: svc:prod", " svc", "prod", true},
		{"workload-instance:repository:r:svc:prod", "svc", "prod", false},
		{"workload-instance:svc:staging", "svc", "prod", false},
		{"workload-instance::prod", "", "prod", false},
		{"workload-instance:svc:", "svc", "", false},
		{"", "", "", false},
		{"workload:svc", "svc", "prod", false},
	}
	for _, tc := range cases {
		if got := IsLegacyInstanceID(tc.id, tc.name, tc.env); got != tc.want {
			t.Errorf("IsLegacyInstanceID(%q, %q, %q) = %v, want %v", tc.id, tc.name, tc.env, got, tc.want)
		}
	}
}

func TestTwinInstanceID(t *testing.T) {
	if got := TwinInstanceID("repository:r", "svc", "prod"); got != "workload-instance:repository:r:svc:prod" {
		t.Fatalf("TwinInstanceID = %q", got)
	}
	if TwinInstanceID("", "svc", "prod") != "" || TwinInstanceID("repository:r", "", "prod") != "" || TwinInstanceID("repository:r", "svc", "") != "" {
		t.Fatal("blank segment must yield empty TwinInstanceID")
	}
	if TwinInstanceID("repository:r", "svc", "us:east") != "" || TwinInstanceID("repository:r", "a:b", "prod") != "" {
		t.Fatal("colon in name or environment must yield empty TwinInstanceID")
	}
	if got := TwinInstanceID(" repository:r ", " svc ", " prod "); got != "workload-instance:repository:r:svc:prod" {
		t.Fatalf("padded TwinInstanceID = %q", got)
	}
}

func TestEvaluateSupersededLegacyInstancesEligible(t *testing.T) {
	t.Run("edge only with blank workload_id", func(t *testing.T) {
		c := cand("svc", "repository:a")
		f := supersededBase(c, "prod")
		f.PropInstances = nil
		f.Instances[c.ID][0].WorkloadID = ""
		v := Evaluate(f)[0]
		if !v.Eligible || v.BlockedReason != BlockedNone {
			t.Fatalf("got eligible=%v reason=%q rels=%v, want eligible", v.Eligible, v.BlockedReason, v.Relationships)
		}
		if got := (Report{Verdicts: []Verdict{v}}).WithScopedTwin(); got != 1 {
			t.Fatalf("WithScopedTwin() = %d, want 1", got)
		}
	})

	t.Run("property only without INSTANCE_OF edge", func(t *testing.T) {
		c := cand("svc", "repository:a")
		f := supersededBase(c, "prod")
		f.EdgeInstances = nil
		f.Relationships[c.ID] = []Relationship{definesFromRepo(c.RepoID)}
		f.InstanceRelationships[f.Instances[c.ID][0].ID] = []Relationship{deploySourceRepo(c.RepoID), runsOnPlatform("platform:gke")}
		v := Evaluate(f)[0]
		if !v.Eligible || v.BlockedReason != BlockedNone {
			t.Fatalf("got eligible=%v reason=%q rels=%v, want eligible", v.Eligible, v.BlockedReason, v.Relationships)
		}
	})

	t.Run("both edge and property with multi-instance and safe edges", func(t *testing.T) {
		c := cand("svc", "repository:a")
		f := supersededBase(c, "dev", "staging", "prod")
		f.Relationships[c.ID] = append(f.Relationships[c.ID], sameName())
		v := Evaluate(f)[0]
		if !v.Eligible || v.BlockedReason != BlockedNone {
			t.Fatalf("got eligible=%v reason=%q rels=%v, want eligible", v.Eligible, v.BlockedReason, v.Relationships)
		}
	})

	t.Run("padded name and repo_id on workload and instance", func(t *testing.T) {
		c := Candidate{ID: "workload: svc ", Name: " svc ", RepoID: " repository:a "}
		f := supersededBase(c, "prod")
		v := Evaluate(f)[0]
		if !v.Eligible || v.BlockedReason != BlockedNone {
			t.Fatalf("got eligible=%v reason=%q rels=%v, want eligible", v.Eligible, v.BlockedReason, v.Relationships)
		}
	})

	t.Run("superseded instances still allow workload unsafe relationship to report relationships", func(t *testing.T) {
		c := cand("svc", "repository:a")
		f := supersededBase(c, "prod")
		f.Relationships[c.ID] = append(f.Relationships[c.ID], Relationship{Type: "DOCUMENTS", OtherID: "repository:doc", OtherLabels: []string{"Repository"}})
		v := Evaluate(f)[0]
		if v.Eligible || v.BlockedReason != BlockedRelationships || v.Relationships["DOCUMENTS"] != 1 {
			t.Fatalf("got eligible=%v reason=%q rels=%v, want blocked relationships DOCUMENTS=1", v.Eligible, v.BlockedReason, v.Relationships)
		}
		if got := (Report{Verdicts: []Verdict{v}}).WithScopedTwin(); got != 1 {
			t.Fatalf("WithScopedTwin() = %d, want 1", got)
		}
	})
}

func TestEvaluateSupersededLegacyInstancesBlockedCases(t *testing.T) {
	cases := []struct {
		name  string
		build func() Facts
	}{
		{
			name: "missing canonical instance twin",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.InstanceTwins = nil
				return f
			},
		},
		{
			name: "mixed 1 superseded + 1 unsuperseded instance",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "dev", "prod")
				delete(f.InstanceTwins, TwinInstanceID(c.RepoID, c.Name, "prod"))
				return f
			},
		},
		{
			name: "cross-repo instance repo_id != workload repo_id",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0].RepoID = "repository:other"
				return f
			},
		},
		{
			name: "blank instance repo_id",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0].RepoID = "   "
				return f
			},
		},
		{
			name: "stamped instance HasGeneration",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0].HasGeneration = true
				return f
			},
		},
		{
			name: "canonical-shaped instance ID",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0].ID = TwinInstanceID(c.RepoID, c.Name, "prod")
				return f
			},
		},
		{
			name: "instance workload_id pointing to another workload",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0].WorkloadID = "workload:other"
				return f
			},
		},
		{
			name: "unsafe instance edge USES to CloudResource",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				instID := f.Instances[c.ID][0].ID
				f.InstanceRelationships[instID] = append(f.InstanceRelationships[instID], Relationship{
					Type: "USES", Outgoing: true, OtherID: "cloud:bucket", OtherLabels: []string{"CloudResource"},
				})
				return f
			},
		},
		{
			name: "second INSTANCE_OF edge on instance to another Workload",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				instID := f.Instances[c.ID][0].ID
				f.InstanceRelationships[instID] = append(f.InstanceRelationships[instID], instOfWorkload("workload:other"))
				return f
			},
		},
		{
			name: "incoming DEPLOYMENT_SOURCE on instance is unsafe",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				instID := f.Instances[c.ID][0].ID
				f.InstanceRelationships[instID] = append(f.InstanceRelationships[instID], Relationship{
					Type: "DEPLOYMENT_SOURCE", Outgoing: false, OtherID: c.RepoID, OtherLabels: []string{"Repository"},
				})
				return f
			},
		},
		{
			name: "instance twin linked to wrong workload",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				ciID := TwinInstanceID(c.RepoID, c.Name, "prod")
				f.InstanceTwins[ciID] = []InstanceTwin{{ID: ciID, WorkloadID: "workload:repository:b:svc", RepoID: c.RepoID}}
				return f
			},
		},
		{
			name: "instance twin has wrong repo_id",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				ciID := TwinInstanceID(c.RepoID, c.Name, "prod")
				f.InstanceTwins[ciID] = []InstanceTwin{{ID: ciID, WorkloadID: TwinID(c.RepoID, c.Name), RepoID: "repository:other"}}
				return f
			},
		},
		{
			name: "stub row with empty instance_id fails closed",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID] = []InstanceRef{{}}
				return f
			},
		},
		{
			name: "EdgeInstances true with empty Instances slice fails closed",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances = nil
				return f
			},
		},
		{
			name: "instance name mismatch",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0] = legacyInst("other", c.RepoID, "prod", c.ID)
				return f
			},
		},
		{
			name: "instance environment contains colon",
			build: func() Facts {
				c := cand("svc", "repository:a")
				f := supersededBase(c, "prod")
				f.Instances[c.ID][0] = legacyInst(c.Name, c.RepoID, "us:east", c.ID)
				return f
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Evaluate(tc.build())[0]
			if v.Eligible || v.BlockedReason != BlockedHasInstances {
				t.Fatalf("got eligible=%v reason=%q, want blocked %q", v.Eligible, v.BlockedReason, BlockedHasInstances)
			}
			if got := (Report{Verdicts: []Verdict{v}}).WithScopedTwin(); got != 0 {
				t.Fatalf("WithScopedTwin() = %d, want 0", got)
			}
		})
	}
}

func TestEvaluateZeroFalseDeletionWithoutTwinOrWithBlankRepo(t *testing.T) {
	t.Run("legacy workload without twin and with instances reports has_instances", func(t *testing.T) {
		c := cand("solo", "repository:a")
		f := supersededBase(c, "prod")
		f.Twins = nil
		v := Evaluate(f)[0]
		if v.Eligible || v.BlockedReason != BlockedHasInstances {
			t.Fatalf("got eligible=%v reason=%q, want blocked %q", v.Eligible, v.BlockedReason, BlockedHasInstances)
		}
	})

	t.Run("legacy workload without twin and without instances reports no_twin", func(t *testing.T) {
		c := cand("solo", "repository:a")
		v := Evaluate(Facts{Candidates: []Candidate{c}})[0]
		if v.Eligible || v.BlockedReason != BlockedNoTwin {
			t.Fatalf("got eligible=%v reason=%q, want blocked %q", v.Eligible, v.BlockedReason, BlockedNoTwin)
		}
	})

	t.Run("legacy workload with blank repo_id and instances reports has_instances", func(t *testing.T) {
		c := Candidate{ID: "workload:solo", Name: "solo", RepoID: "  "}
		f := Facts{
			Candidates:    []Candidate{c},
			EdgeInstances: map[string]bool{c.ID: true},
			Instances:     map[string][]InstanceRef{c.ID: {legacyInst("solo", "", "prod", c.ID)}},
		}
		v := Evaluate(f)[0]
		if v.Eligible || v.BlockedReason != BlockedHasInstances {
			t.Fatalf("got eligible=%v reason=%q, want blocked %q", v.Eligible, v.BlockedReason, BlockedHasInstances)
		}
	})
}

func TestDeleteNeo4jCypherStructureAndLabelPredicates(t *testing.T) {
	for _, needle := range []string{
		"SET w.__eshu_retire_lock = true",
		"REMOVE w.__eshu_retire_lock",
		"OPTIONAL MATCH (ie:WorkloadInstance)-[:INSTANCE_OF]->(w)",
		"OPTIONAL MATCH (ip:WorkloadInstance)",
		"FOREACH (x IN insts | SET x.__eshu_retire_lock = true REMOVE x.__eshu_retire_lock)",
		"WHERE NOT i IN insts",
		"AND NOT i IN insts",
		"'Workload' IN labels(io)",
		"'Repository' IN labels(io)",
		"'Platform' IN labels(io)",
		"'WorkloadInstance' IN labels(o)",
		"FOREACH (x IN insts | DETACH DELETE x)",
		"DETACH DELETE w",
	} {
		if !strings.Contains(DeleteNeo4jCypher, needle) {
			t.Errorf("DeleteNeo4jCypher missing required clause %q", needle)
		}
	}
	if strings.Contains(DeleteNeo4jCypher, "RETURN") {
		t.Error("DeleteNeo4jCypher must not contain RETURN")
	}
}
