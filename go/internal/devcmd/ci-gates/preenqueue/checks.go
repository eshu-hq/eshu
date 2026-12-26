// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func runChecksArm(
	rep *reporter,
	gh GHClient,
	repo, want string,
	prInfo *PRInfo,
	inGroup bool,
	rulesetContexts, manifestContexts []string,
	dispositions []Disposition,
) {
	rulesetSet := toSet(rulesetContexts)
	manifestSet := toSet(manifestContexts)
	nonRulesetSet := make(map[string]struct{})
	for _, c := range manifestContexts {
		if _, req := rulesetSet[c]; !req {
			nonRulesetSet[c] = struct{}{}
		}
	}

	checks, genericRuns, checksBad := collectCheckRunsAndGeneric(rep, gh, repo, want, manifestSet, nonRulesetSet)

	superseded, supBad := findSupersededRedRuns(gh, repo, want, checks)
	checksBad = append(checksBad, supBad...)

	statuses, redStates, statusBad := evaluateCommitStatuses(gh, repo, want, manifestSet)
	checksBad = append(checksBad, statusBad...)

	checksBad = append(checksBad, evaluateManifestContexts(rep, manifestContexts, rulesetSet, checks, statuses, redStates)...)
	checksBad = append(checksBad, evaluateSupersededAndDispositions(rep, checks, genericRuns, superseded, rulesetSet, redStates, dispositions)...)

	mss := "?"
	if prInfo != nil && prInfo.MergeStateStatus != "" {
		mss = prInfo.MergeStateStatus
	}
	groupLabel := ""
	if inGroup {
		groupLabel = "IN-GROUP: "
		if mss != "UNKNOWN" && mss != "CLEAN" {
			checksBad = append(checksBad, fmt.Sprintf("mergeStateStatus=%s", mss))
		}
	} else if mss != "CLEAN" {
		checksBad = append(checksBad, fmt.Sprintf("mergeStateStatus=%s", mss))
	}

	rulesetList := strings.Join(rulesetContexts, ",")
	switch {
	case len(checksBad) == 0 && groupLabel != "":
		rep.pass("checks", fmt.Sprintf("%scomplete; %s=success; mergeStateStatus=%s (PR is in a merge group)", groupLabel, rulesetList, mss))
	case len(checksBad) == 0:
		rep.pass("checks", fmt.Sprintf("complete; %s=success; mergeStateStatus=CLEAN", rulesetList))
	default:
		rep.fail("checks", fmt.Sprintf("%s%s; ", groupLabel, strings.Join(checksBad, "; ")))
	}
}

func collectCheckRunsAndGeneric(
	rep *reporter,
	gh GHClient,
	repo, want string,
	manifestSet, nonRulesetSet map[string]struct{},
) (checks, genericRuns []CheckRun, checksBad []string) {
	var err error
	checks, err = gh.CheckRuns(repo, want, false)
	if err != nil {
		var apiErr *ghAPIError
		if errors.As(err, &apiErr) {
			checksBad = append(checksBad, fmt.Sprintf("gh api check-runs read failed %s", apiErr.Error()))
		} else {
			checksBad = append(checksBad, "gh api check-runs returned unparseable rows")
		}
		return nil, nil, checksBad
	}
	if len(checks) == 0 {
		checksBad = append(checksBad, fmt.Sprintf("no check rows reported for %s", want))
		return checks, nil, checksBad
	}

	topSuite := make(map[string]int64)
	for _, r := range checks {
		if r.Suite != 0 && r.Suite > topSuite[r.Name] {
			topSuite[r.Name] = r.Suite
		}
	}

	var tally []CheckRun
	for _, r := range checks {
		_, inManifest := manifestSet[r.Name]
		if !inManifest || r.Suite == 0 || r.Suite == topSuite[r.Name] {
			tally = append(tally, r)
		}
	}
	for _, r := range tally {
		if _, nonReq := nonRulesetSet[r.Name]; !nonReq {
			genericRuns = append(genericRuns, r)
		}
	}

	var pending, failing, unknown int
	var pendingNames, failingNames []string
	for _, r := range genericRuns {
		if r.Status != "completed" {
			pending++
			pendingNames = append(pendingNames, r.Name)
		} else if isFailingConclusion(r.Conclusion) {
			failing++
			failingNames = append(failingNames, r.Name)
		} else if !isKnownConclusion(r.Conclusion) {
			unknown++
		}
	}
	rep.note("checks", fmt.Sprintf("rows=%d pending=%d fail=%d unknown=%d", len(checks), pending, failing, unknown))

	multiNames := reportMultiSuiteChecks(rep, checks)
	orphanHint := fmt.Sprintf(" -- older run on the same SHA still counted; GitHub defines no winner across suites; wait for or cancel the orphan (gh run list --commit %s)", want)
	formatRowsEntry := func(label string, count int, names []string) string {
		uniq := uniqueSorted(names)
		hint := ""
		for _, n := range uniq {
			if _, multi := multiNames[n]; multi {
				hint = orphanHint
				break
			}
		}
		return fmt.Sprintf("%s=%d: %s%s", label, count, strings.Join(uniq, ", "), hint)
	}

	if pending > 0 {
		rep.note("checks", formatRowsEntry("pending", pending, pendingNames))
	}
	if failing > 0 {
		checksBad = append(checksBad, formatRowsEntry("fail", failing, failingNames))
	}
	if unknown > 0 {
		checksBad = append(checksBad, fmt.Sprintf("unclassified=%d", unknown))
	}
	return checks, genericRuns, checksBad
}

func reportMultiSuiteChecks(rep *reporter, checks []CheckRun) map[string]struct{} {
	suitesByName := make(map[string]map[int64]struct{})
	for _, r := range checks {
		if suitesByName[r.Name] == nil {
			suitesByName[r.Name] = make(map[int64]struct{})
		}
		suitesByName[r.Name][r.Suite] = struct{}{}
	}
	multiNames := make(map[string]struct{})
	allNames := make([]string, 0, len(suitesByName))
	for name := range suitesByName {
		allNames = append(allNames, name)
	}
	sort.Strings(allNames)
	for _, name := range allNames {
		if len(suitesByName[name]) > 1 {
			multiNames[name] = struct{}{}
			sids := make([]int64, 0, len(suitesByName[name]))
			for s := range suitesByName[name] {
				sids = append(sids, s)
			}
			sort.Slice(sids, func(i, j int) bool { return sids[i] < sids[j] })
			parts := make([]string, len(sids))
			for i, s := range sids {
				parts[i] = strconv.FormatInt(s, 10)
			}
			rep.note("checks", fmt.Sprintf("multi-suite: %s (%d suites: %s)", name, len(sids), strings.Join(parts, ", ")))
		}
	}
	return multiNames
}

func findSupersededRedRuns(gh GHClient, repo, want string, checks []CheckRun) ([]CheckRun, []string) {
	if len(checks) == 0 {
		return nil, nil
	}
	allRuns, allErr := gh.CheckRuns(repo, want, true)
	if allErr != nil {
		var apiErr *ghAPIError
		if errors.As(allErr, &apiErr) {
			return nil, []string{fmt.Sprintf("gh api check-runs filter=all read failed %s", apiErr.Error())}
		}
		return nil, []string{"gh api check-runs filter=all returned unparseable rows"}
	}
	latestIDs := make(map[int64]struct{}, len(checks))
	for _, r := range checks {
		if r.ID != nil {
			latestIDs[*r.ID] = struct{}{}
		}
	}
	var superseded []CheckRun
	for _, r := range allRuns {
		if r.ID == nil || r.Status != "completed" || !isSupersededRedConclusion(r.Conclusion) {
			continue
		}
		if _, inLatest := latestIDs[*r.ID]; !inLatest {
			superseded = append(superseded, r)
		}
	}
	return superseded, nil
}

func evaluateCommitStatuses(
	gh GHClient,
	repo, want string,
	manifestSet map[string]struct{},
) ([]CommitStatus, map[string]string, []string) {
	redStates := make(map[string]string)
	statuses, statusErr := gh.CommitStatuses(repo, want)
	if statusErr != nil {
		var apiErr *ghAPIError
		if errors.As(statusErr, &apiErr) {
			return nil, redStates, []string{fmt.Sprintf("gh api commit status read failed %s", apiErr.Error())}
		}
		return nil, redStates, []string{"gh api commit status returned unparseable JSON"}
	}

	nonManifestRed := make(map[string]string)
	reviewdPending := make(map[string]string)
	for _, st := range statuses {
		if _, inManifest := manifestSet[st.Context]; !inManifest {
			if st.State == "failure" || st.State == "error" {
				if _, exists := nonManifestRed[st.Context]; !exists {
					nonManifestRed[st.Context] = st.State
				}
			}
		}
		if isReviewdContext(st.Context) && (st.State == "pending" || st.State == "expected") {
			if _, exists := reviewdPending[st.Context]; !exists {
				reviewdPending[st.Context] = st.State
			}
		}
	}

	var checksBad []string
	for _, ctx := range sortedMapKeys(nonManifestRed) {
		if ctx == "" {
			continue
		}
		st := nonManifestRed[ctx]
		redStates[ctx] = st
		checksBad = append(checksBad, fmt.Sprintf("%s=%s (commit status; latest-attempt red cannot be dispositioned)", ctx, st))
	}
	for _, ctx := range sortedMapKeys(reviewdPending) {
		if ctx == "" {
			continue
		}
		st := reviewdPending[ctx]
		redStates[ctx] = st
		checksBad = append(checksBad, fmt.Sprintf("%s=%s (reviewd still running; wait for reviewd)", ctx, st))
	}
	return statuses, redStates, checksBad
}

func evaluateManifestContexts(
	rep *reporter,
	manifestContexts []string,
	rulesetSet map[string]struct{},
	checks []CheckRun,
	statuses []CommitStatus,
	redStates map[string]string,
) []string {
	var checksBad []string
	for _, ctx := range manifestContexts {
		ctxState, newestSuite, supSuites := evaluateManifestCheckRun(checks, ctx)
		if len(supSuites) > 0 {
			parts := make([]string, len(supSuites))
			for i, s := range supSuites {
				parts[i] = strconv.FormatInt(s, 10)
			}
			rep.note("checks", fmt.Sprintf("%s: newest suite %d wins; superseded suite(s): %s", ctx, newestSuite, strings.Join(parts, ", ")))
		}
		if ctxState == "absent" {
			ctxState = firstCommitStatusState(statuses, ctx)
		}
		if _, req := rulesetSet[ctx]; req {
			if ctxState != "success" {
				if !isReviewdContext(ctx) || (ctxState != "pending" && ctxState != "expected") || redStates[ctx] == "" {
					checksBad = append(checksBad, fmt.Sprintf("%s=%s", ctx, ctxState))
				}
			}
			continue
		}
		switch ctxState {
		case "success", "skipped", "neutral":
		case "pending", "absent":
			if !isReviewdContext(ctx) || ctxState != "pending" {
				rep.note("checks", fmt.Sprintf("%s=%s (not ruleset-required; does not block)", ctx, ctxState))
			}
		default:
			redStates[ctx] = ctxState
			checksBad = append(checksBad, fmt.Sprintf("%s=%s (latest-attempt red cannot be dispositioned)", ctx, ctxState))
		}
	}
	return checksBad
}

func evaluateSupersededAndDispositions(
	rep *reporter,
	checks, genericRuns, superseded []CheckRun,
	rulesetSet map[string]struct{},
	redStates map[string]string,
	dispositions []Disposition,
) []string {
	latestAttemptIsGreen := func(name string) bool {
		if redStates[name] != "" {
			return false
		}
		count := 0
		for _, r := range checks {
			if r.Name != name {
				continue
			}
			count++
			if r.Status != "completed" || !isGreenConclusion(r.Conclusion) {
				return false
			}
		}
		return count > 0
	}

	dispSet := make(map[string]struct{}, len(dispositions))
	for _, d := range dispositions {
		dispSet[d.Context] = struct{}{}
	}

	supByName := make(map[string][]CheckRun)
	for _, r := range superseded {
		supByName[r.Name] = append(supByName[r.Name], r)
	}
	supNames := make([]string, 0, len(supByName))
	for name := range supByName {
		supNames = append(supNames, name)
	}
	sort.Strings(supNames)

	var checksBad []string
	for _, supName := range supNames {
		rows := supByName[supName]
		entry := formatSupersededEntry(rows)
		switch {
		case isReviewdContext(supName):
			checksBad = append(checksBad, fmt.Sprintf("superseded-red=%d: %s %s; reviewd cannot be dispositioned", len(rows), supName, entry))
		case inSet(rulesetSet, supName):
			checksBad = append(checksBad, fmt.Sprintf("superseded-red=%d: %s %s; ruleset-required check cannot be dispositioned", len(rows), supName, entry))
		case !latestAttemptIsGreen(supName):
			checksBad = append(checksBad, fmt.Sprintf("superseded-red=%d: %s %s; latest attempt is not green and cannot be dispositioned", len(rows), supName, entry))
		case !inSet(dispSet, supName):
			checksBad = append(checksBad, fmt.Sprintf("superseded-red=%d: %s %s; a rerun went green but this attempt completed red on the same head; pass --dispositioned %s=<issue-or-reason> to accept", len(rows), supName, entry, supName))
		}
	}

	for _, d := range dispositions {
		ctx := d.Context
		supRows := len(supByName[ctx])
		var state string
		switch {
		case isReviewdContext(ctx):
			state = "ignored: reviewd cannot be dispositioned"
		case inSet(rulesetSet, ctx):
			state = "ignored: ruleset-required"
		default:
			redState := redStates[ctx]
			failingGeneric := 0
			for _, r := range genericRuns {
				if r.Name == ctx && r.Status == "completed" && isFailingConclusion(r.Conclusion) {
					failingGeneric++
				}
			}
			switch {
			case redState != "" || failingGeneric > 0:
				state = "ignored: latest-attempt red cannot be dispositioned"
			case supRows > 0:
				if latestAttemptIsGreen(ctx) {
					state = fmt.Sprintf("applied: %d superseded red attempt(s)", supRows)
				} else {
					state = "ignored: latest attempt is not green"
				}
			default:
				state = "unused: no superseded red attempt"
			}
		}
		rep.note("checks", fmt.Sprintf("dispositioned: %s=%s (%s)", ctx, d.Reason, state))
	}
	return checksBad
}
