// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"net/url"
	"strings"

	cicdrunv1 "github.com/eshu-hq/eshu-sdk/factschema/cicdrun/v1"
	environment "github.com/eshu-hq/eshu/go/internal/env/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// decodedCICDDeploymentEvent pairs a ci.deployment_event envelope with its
// once-decoded typed value. A deployment event carries no run_id field --
// GitHub's Deployments API has no run identity of its own, though a
// deployment_status log_url addresses the run that produced it -- so,
// unlike the run-scoped kinds in ci_cd_run_correlation_decode.go, this
// evidence cannot be bucketed under a run during the decode pass. It is
// decoded once during the build phase and attached run-side by
// attachDeploymentEventsToRuns (exact log_url link first, sha fan-out
// second), the same repo/commit-scoped attach pattern
// attachWorkflowImagesToRuns already established for
// ci.workflow_image_evidence (#5424).
type decodedCICDDeploymentEvent struct {
	envelope facts.Envelope
	evidence cicdrunv1.DeploymentEvent
}

// deploymentEventLogURLRunID extracts the provider run id a deployment
// status event's log_url names. Only a strict GitHub Actions run URL is
// read: provider github_actions (case-insensitive), https scheme, host
// github.com (this package has no GHES host configuration, so no other
// host is trusted), and path exactly
// /<owner>/<repo>/actions/runs/<digits> with an optional
// /job/<digits>, /jobs/<digits>, or /attempts/<digits> suffix. Anything
// else -- a relative URL, a non-https scheme, an unrelated host, a
// non-numeric run id, missing owner/repo segments, or extra prefix
// segments such as /<owner>/<repo>/blob/main/actions/runs/<id> -- yields
// "" and the caller falls back to the sha join instead of guessing. A
// log_url is producer-supplied text, so a loose substring match would let
// any URL containing /actions/runs/<digits> forge a run link.
func deploymentEventLogURLRunID(event *decodedCICDDeploymentEvent) string {
	if !strings.EqualFold(trimmedCICDField(event.evidence.Provider), "github_actions") {
		return ""
	}
	raw := TrimmedCICDPtr(event.evidence.LogURL)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.User != nil {
		return ""
	}
	if !strings.EqualFold(parsed.Hostname(), "github.com") {
		return ""
	}
	switch parsed.Port() {
	case "", "443":
	default:
		return ""
	}
	// Strip at most one trailing slash; every other empty segment is rejected
	// by the fixed-length segment checks below.
	path := strings.TrimSuffix(parsed.Path, "/")
	segments := strings.Split(path, "/")
	// ["", owner, repo, "actions", "runs", runID] plus an optional
	// two-segment suffix.
	switch len(segments) {
	case 6, 8:
	default:
		return ""
	}
	if segments[0] != "" {
		return ""
	}
	if !isValidGitHubPathSegment(segments[1]) || !isValidGitHubPathSegment(segments[2]) {
		return ""
	}
	if segments[3] != "actions" {
		return ""
	}
	if segments[4] != "runs" {
		return ""
	}
	if !isAllDigits(segments[5]) {
		return ""
	}
	if len(segments) == 8 {
		switch segments[6] {
		case "job", "jobs", "attempts":
		default:
			return ""
		}
		if !isAllDigits(segments[7]) {
			return ""
		}
	}
	return segments[5]
}

func isValidGitHubPathSegment(segment string) bool {
	switch segment {
	case "", ".", "..":
		return false
	default:
		return true
	}
}

// isAllDigits reports whether value is a non-empty all-digit string, the
// shape GitHub run, job, and attempt ids carry in a run URL.
func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// deploymentEventRepositoryMismatch reports whether the repository gate
// rejects pairing event with a run in runRepository: only when BOTH sides
// name a repository and they disagree, so a producer that omits the
// optional field keeps the sha-only behaviour rather than losing its
// events. A commit sha is only unique within a repository, and the same
// holds for a provider run id.
func deploymentEventRepositoryMismatch(runRepository string, event *decodedCICDDeploymentEvent) bool {
	eventRepository := TrimmedCICDPtr(event.evidence.RepositoryID)
	return runRepository != "" && eventRepository != "" && runRepository != eventRepository
}

// attachDeploymentEventsToRuns joins each already-decoded ci.deployment_event
// (decodedCICDDeploymentEvent, decoded once during the build phase and never
// re-decoded here) to its workflow run.
//
// The exact link wins first: a deployment_status log_url names the very
// run that produced the status (deploymentEventLogURLRunID), so an event
// whose log_url resolves to exactly one in-scope run attaches there and
// nowhere else -- even when its sha matches a different run's head sha, and
// even when its sha matches nothing (a deployment's sha is the deployed
// commit, which routinely differs from the deploying run's head sha on
// merge commits and re-deploys; joining on sha alone silently dropped
// those events, #13512). The repository gate applies on this path too, and
// a gated exact link fails closed rather than falling back to a sha attach
// the provider link contradicts. Once a log_url carries a valid run_id it
// pins the event to that run: a run_id with several attempts in scope (the
// URL carries no attempt) may still sha-attach, but only within those
// attempts, and a run_id naming no in-scope run fails closed entirely.
// Only an event whose log_url carries no valid run_id uses the
// unrestricted sha join.
//
// The sha join fans an event out to EVERY run whose CommitSHA equals the
// event's SHA, both trimmed to preserve the same byte-parity convention
// every other identity comparison in this package follows
// (trimmedCICDField/TrimmedCICDPtr): multiple runs can share a head commit
// (for example a re-run, or two providers observing the same push), and
// each one independently earns the deployment evidence. A run whose own
// decoded CommitSHA is empty (CommitSHA is optional on cicdrunv1.Run)
// matches nothing on this path, so an event that also carries an empty sha
// can never join under a shared empty-string key.
func attachDeploymentEventsToRuns(runs map[string]*cicdRunEvidence, events []*decodedCICDDeploymentEvent) int {
	if len(events) == 0 {
		return 0
	}
	// Track which events were rejected for a repository mismatch and which
	// found a home, so the counter can report events actually LOST rather than
	// rejected (run, event) pairs. An event fans out to every run sharing its
	// sha by design, so a pair count multiplies by the fan-out and overstates
	// the loss; an event rejected by run A but attached to run B was never
	// lost at all.
	rejected := map[*decodedCICDDeploymentEvent]struct{}{}
	attached := map[*decodedCICDDeploymentEvent]struct{}{}

	// Resolve the exact log_url links before the sha fan-out. runsByRunID
	// groups attempts under (provider, run_id), provider folded to lower
	// case so a valid github_actions link resolves regardless of producer
	// casing: exactly one candidate is an exact link, zero means the named
	// run is out of scope (fail closed -- a valid provider link outranks
	// any coincidental sha match on an unrelated run), and several means
	// the attempt-blind URL is ambiguous, so sha may only tie-break within
	// those attempts (pinned).
	runsByRunID := map[string][]*cicdRunEvidence{}
	for _, ev := range runs {
		key := strings.ToLower(trimmedCICDField(ev.runDecoded.Provider)) + ":" + trimmedCICDField(ev.runDecoded.RunID)
		runsByRunID[key] = append(runsByRunID[key], ev)
	}
	exact := map[*decodedCICDDeploymentEvent]*cicdRunEvidence{}
	exactRejected := map[*decodedCICDDeploymentEvent]struct{}{}
	pinned := map[*decodedCICDDeploymentEvent]map[*cicdRunEvidence]struct{}{}
	for _, event := range events {
		runID := deploymentEventLogURLRunID(event)
		if runID == "" {
			continue
		}
		candidates := runsByRunID[strings.ToLower(trimmedCICDField(event.evidence.Provider))+":"+runID]
		switch {
		case len(candidates) == 0:
			exactRejected[event] = struct{}{}
		case len(candidates) > 1:
			set := make(map[*cicdRunEvidence]struct{}, len(candidates))
			for _, candidate := range candidates {
				set[candidate] = struct{}{}
			}
			pinned[event] = set
		default:
			if deploymentEventRepositoryMismatch(TrimmedCICDPtr(candidates[0].runDecoded.RepositoryID), event) {
				exactRejected[event] = struct{}{}
				rejected[event] = struct{}{}
				continue
			}
			exact[event] = candidates[0]
		}
	}

	for _, ev := range runs {
		runCommit := TrimmedCICDPtr(ev.runDecoded.CommitSHA)
		runRepository := TrimmedCICDPtr(ev.runDecoded.RepositoryID)
		var matched []*decodedCICDDeploymentEvent
		for _, event := range events {
			if target, ok := exact[event]; ok {
				if target == ev {
					attached[event] = struct{}{}
					matched = append(matched, event)
				}
				continue
			}
			if _, gated := exactRejected[event]; gated {
				continue
			}
			if set, isPinned := pinned[event]; isPinned {
				if _, allowed := set[ev]; !allowed {
					continue
				}
			}
			if runCommit == "" || trimmedCICDField(event.evidence.SHA) != runCommit {
				continue
			}
			// A commit sha is only unique within a repository. One ci_cd_run
			// scope is one repository today (source.go partitions by
			// target.Repository), so sha alone cannot currently cross-join --
			// but the fact already carries RepositoryID, and leaving it unread
			// means a scope that ever spans repositories would silently attach
			// one repository's deployment to another's run on a shared commit.
			// The sibling attachWorkflowImagesToRuns gates on repository first
			// for the same reason (deploymentEventRepositoryMismatch).
			if deploymentEventRepositoryMismatch(runRepository, event) {
				rejected[event] = struct{}{}
				continue
			}
			attached[event] = struct{}{}
			matched = append(matched, event)
		}
		ev.deploymentEvents = matched
	}
	lost := 0
	for event := range rejected {
		if _, ok := attached[event]; !ok {
			lost++
		}
	}
	return lost
}

// cicdDeploymentEventStateRank orders a deployment event's provider-reported
// State for deterministic selection: a "success" state is the strongest
// evidence of the environment actually deployed to, "in_progress" is the next
// best (a deployment underway), and every other state (including absent,
// pending, failure, error, inactive, queued) ranks lowest. The rank is
// case-insensitive because free-string provider fields are not guaranteed to
// arrive in one case.
func cicdDeploymentEventStateRank(event *decodedCICDDeploymentEvent) int {
	switch strings.ToLower(TrimmedCICDPtr(event.evidence.State)) {
	case "success":
		return 2
	case "in_progress":
		return 1
	default:
		return 0
	}
}

// cicdDeploymentEventPromotable reports whether a deployment event's provider
// state is evidence that something was actually deployed to the environment.
//
// Only "success" and "in_progress" qualify. A deployment with no status yet, or
// whose latest status is pending, queued, failure, error, or inactive, did not
// put anything in that environment: "failure" and "error" mean the deployment
// did not land, "inactive" means it was superseded or rolled back, and
// "pending"/"queued" mean it has not started. Publishing any of those as
// environment_evidence=deploy_event would tell #5426 -- and the API contract --
// that a failed or reverted deploy is deployment truth.
//
// An absent state is treated as not promotable rather than assumed good. The
// field is optional on the contract, so a producer that omits it has told us
// nothing about whether the deploy succeeded, and the declared path remains a
// better answer than an unverified claim.
func cicdDeploymentEventPromotable(event *decodedCICDDeploymentEvent) bool {
	switch strings.ToLower(TrimmedCICDPtr(event.evidence.State)) {
	case "success", "in_progress":
		return true
	default:
		return false
	}
}

// deploymentEventOutranks reports whether candidate must be preferred over
// current under the deterministic selection order selectDeploymentEvent
// applies: state rank first (see cicdDeploymentEventStateRank), then the
// highest deployment_id compared as strings, then the highest status_id
// compared as strings. Comparing the id fields as strings (not parsed as
// integers) keeps the tie-break total and side-effect-free for a provider id
// that is not purely numeric, at the cost of "10" sorting before "9" -- an
// accepted trade because the id fields exist here only to make selection
// deterministic, not to assert a numeric ordering of provider events.
func deploymentEventOutranks(candidate, current *decodedCICDDeploymentEvent) bool {
	if candidateRank, currentRank := cicdDeploymentEventStateRank(candidate), cicdDeploymentEventStateRank(current); candidateRank != currentRank {
		return candidateRank > currentRank
	}
	if candidateID, currentID := trimmedCICDField(candidate.evidence.DeploymentID), trimmedCICDField(current.evidence.DeploymentID); candidateID != currentID {
		return candidateID > currentID
	}
	return TrimmedCICDPtr(candidate.evidence.StatusID) > TrimmedCICDPtr(current.evidence.StatusID)
}

// selectDeploymentEvent deterministically picks one winning event from a
// run's attached deployment events, per deploymentEventOutranks. It never
// depends on slice order: the same set of events, fed in any order, always
// selects the same winner. Returns nil for an empty slice.
func selectDeploymentEvent(events []*decodedCICDDeploymentEvent) *decodedCICDDeploymentEvent {
	if len(events) == 0 {
		return nil
	}
	winner := events[0]
	for _, candidate := range events[1:] {
		if deploymentEventOutranks(candidate, winner) {
			winner = candidate
		}
	}
	return winner
}

// classifyCICDDeploymentEventEnvironment resolves the environment evidence a
// run's attached deployment events supply, if any: the winning event's
// Environment, canonicalized through the same environment.Canonical the
// declared (ci.environment_observation) path already uses, plus the winning
// event's own fact ID for EvidenceFactIDs attribution. ok is false when the
// run has no attached deployment events, signaling classifyCICDRunEvidence to
// fall back to the declared path.
func classifyCICDDeploymentEventEnvironment(events []*decodedCICDDeploymentEvent) (env string, factID string, ok bool) {
	// Consider only events whose state is evidence of an actual deployment.
	// Filtering BEFORE selection rather than rejecting after it matters: a run
	// carrying both an old success and a newer inactive must not have the
	// success win and report the environment as still deployed, and a run whose
	// only events are failures must fall back to the declared path rather than
	// resolve to nothing.
	promotable := make([]*decodedCICDDeploymentEvent, 0, len(events))
	for _, event := range events {
		if cicdDeploymentEventPromotable(event) {
			promotable = append(promotable, event)
		}
	}
	winner := selectDeploymentEvent(promotable)
	if winner == nil {
		return "", "", false
	}
	canonical := environment.Canonical(trimmedCICDField(winner.evidence.Environment))
	if canonical == "" {
		// An event whose environment canonicalizes to nothing carries no
		// deployment truth. Reporting ok here would suppress the declared
		// fallback and publish an empty environment stamped
		// environment_evidence=deploy_event, which #5426 reads as deployment
		// truth. The typed decode only enforces presence and non-null, not
		// non-empty, and the contract module serves external collectors and
		// cassettes as well as this repo's collector, so the guard belongs
		// here rather than only at the emitter.
		return "", "", false
	}
	return canonical, winner.envelope.FactID, true
}
