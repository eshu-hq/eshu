// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
)

// mainRef is the ref a rebase replays onto.
const mainRef = attestation.DefaultBaseRef

// replayResult is what replaying the anchor's commits onto main measured.
type replayResult struct {
	replayed int
	// choices maps each conflicted file to the choice lines its resolutions made.
	choices map[string]int
	// tip is the last replayed commit; added commits come after it.
	tip   string
	added int
}

func (r replayResult) files() []string {
	names := make([]string, 0, len(r.choices))
	for name := range r.choices {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r replayResult) totalChoices() int {
	total := 0
	for _, n := range r.choices {
		total += n
	}
	return total
}

// rewrittenPush handles a branch whose history was rewritten (ruling 5.3).
func (c laneContext) rewrittenPush(v attestation.LaneVerdict) attestation.LaneVerdict {
	res, err := c.replay()
	v.Counts = map[string]int{"replayed_commits": res.replayed, "conflicted_files": len(res.choices), "choice_lines": res.totalChoices(), "added_commits": res.added}
	if err != nil {
		reason := err.Error()
		v.Failures = []attestation.LaneFailure{
			{Lane: TierS, Reason: "not applicable: history was rewritten, so the anchor is not an ancestor of HEAD"},
			{Lane: RebaseIdentical, Reason: reason},
			{Lane: Row4a, Reason: reason},
			{Lane: ConflictFix, Reason: reason},
		}
		return v
	}
	outcomes := []attestation.LaneFailure{
		{Lane: RebaseIdentical, Reason: c.identicalReason(res)},
		{Lane: Row4a, Reason: c.row4aReason(res)},
		{Lane: ConflictFix, Reason: c.conflictFixReason(res)},
	}
	for i, outcome := range outcomes {
		if outcome.Reason != "" {
			continue
		}
		if res.added > 0 {
			added := c.tierS(res.tip, c.head)
			for key, value := range added.counts {
				v.Counts["added_"+key] = value
			}
			if added.reason != "" {
				outcomes[i].Reason = "added commits fail tier S: " + added.reason
				continue
			}
		}
		v.Passed, v.Lane = true, outcome.Lane
		return v
	}
	v.Failures = append([]attestation.LaneFailure{{Lane: TierS, Reason: "not applicable: history was rewritten, so the anchor is not an ancestor of HEAD"}}, outcomes...)
	return v
}

func (c laneContext) identicalReason(res replayResult) string {
	if len(res.choices) > 0 {
		return fmt.Sprintf("%d conflicted files: the replay is not conflict-free", len(res.choices))
	}
	return ""
}

func (c laneContext) row4aReason(res replayResult) string {
	cap := c.spec.ConflictLanes.Row4a
	files := res.files()
	switch {
	case len(files) == 0:
		return "not applicable: no commit conflicted"
	case len(files) > cap.MaxFiles:
		return fmt.Sprintf("%d conflicted files, cap %d", len(files), cap.MaxFiles)
	}
	for _, name := range files {
		if !c.spec.TierS.FileClasses.matches(name) {
			return fmt.Sprintf("file class: conflicted file %s is not a Markdown, shell, JSON, YAML, test or fixture file", name)
		}
		if reason := c.excludedReason(name); reason != "" {
			return reason
		}
	}
	if total := res.totalChoices(); total > cap.MaxChoiceLines {
		return fmt.Sprintf("%d choice lines, cap %d", total, cap.MaxChoiceLines)
	}
	return ""
}

func (c laneContext) conflictFixReason(res replayResult) string {
	cap := c.spec.ConflictLanes.ConflictFix
	files := res.files()
	switch {
	case len(files) == 0:
		return "not applicable: no commit conflicted"
	case len(files) > cap.MaxFiles:
		return fmt.Sprintf("%d conflicted files, cap %d", len(files), cap.MaxFiles)
	}
	if reason := c.excludedReason(files[0]); reason != "" {
		return reason
	}
	if total := res.totalChoices(); total > cap.MaxChoiceLines {
		return fmt.Sprintf("%d choice lines, cap %d", total, cap.MaxChoiceLines)
	}
	return ""
}

// replay rebuilds each of the anchor's commits on top of main with
// git merge-tree and compares the result with the commit the branch now holds.
func (c laneContext) replay() (replayResult, error) {
	res := replayResult{choices: map[string]int{}}
	mainBase, err := c.g.Text("merge-base", mainRef, c.head)
	if err != nil {
		return res, fmt.Errorf("cannot find the merge base of %s and HEAD: %w", mainRef, err)
	}
	old, err := c.commitList(c.anchor.mergeBase, c.anchor.head, "anchor")
	if err != nil {
		return res, err
	}
	current, err := c.commitList(mainBase, c.head, "branch")
	if err != nil {
		return res, err
	}
	if len(current) < len(old) {
		return res, fmt.Errorf("the branch has %d commits after the rebase but the anchor had %d; a squash or a dropped commit cannot be replayed", len(current), len(old))
	}
	res.tip, res.added = mainBase, len(current)-len(old)
	prev := mainBase
	for i, oldCommit := range old {
		newCommit := current[i]
		if err := c.sameMessage(oldCommit, newCommit); err != nil {
			return res, err
		}
		if err := c.replayOne(&res, prev, oldCommit, newCommit); err != nil {
			return res, err
		}
		res.replayed++
		prev, res.tip = newCommit, newCommit
	}
	return res, nil
}

// commitList returns the first-parent commits of base..tip, oldest first, and
// refuses a range that holds a merge commit.
func (c laneContext) commitList(base, tip, label string) ([]string, error) {
	merges, err := c.g.Text("rev-list", "--min-parents=2", base+".."+tip)
	if err != nil {
		return nil, fmt.Errorf("list merge commits of the %s range: %w", label, err)
	}
	if merges != "" {
		return nil, fmt.Errorf("merge commit %s in the %s range; only a linear history can be replayed", attestation.ShortHash(strings.Fields(merges)[0]), label)
	}
	out, err := c.g.Text("rev-list", "--first-parent", "--reverse", base+".."+tip)
	if err != nil {
		return nil, fmt.Errorf("list commits of the %s range: %w", label, err)
	}
	return strings.Fields(out), nil
}

// sameMessage compares the raw commit messages byte for byte.
func (c laneContext) sameMessage(oldCommit, newCommit string) error {
	oldMessage, err := c.message(oldCommit)
	if err != nil {
		return err
	}
	newMessage, err := c.message(newCommit)
	if err != nil {
		return err
	}
	if !bytes.Equal(oldMessage, newMessage) {
		return fmt.Errorf("the message of %s differs from the anchor's commit %s; a reworded commit is not a replay", attestation.ShortHash(newCommit), attestation.ShortHash(oldCommit))
	}
	return nil
}

func (c laneContext) message(commit string) ([]byte, error) {
	raw, err := c.g.Output("cat-file", "commit", commit)
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", attestation.ShortHash(commit), err)
	}
	_, message, found := bytes.Cut(raw, []byte("\n\n"))
	if !found {
		return nil, nil
	}
	return message, nil
}

// replayOne replays oldCommit onto prev and compares the outcome with
// newCommit. A clean replay must give newCommit's tree. A conflicted replay
// must differ from newCommit only inside the conflict regions.
func (c laneContext) replayOne(res *replayResult, prev, oldCommit, newCommit string) error {
	base, err := c.g.Text("rev-parse", oldCommit+"^")
	if err != nil {
		return fmt.Errorf("commit %s has no parent to replay from: %w", attestation.ShortHash(oldCommit), err)
	}
	out, code, err := c.g.ExitStatus("-c", "merge.conflictStyle=merge", "merge-tree", "--write-tree", "--name-only", "-z", "--merge-base="+base, prev, oldCommit)
	if err != nil {
		return fmt.Errorf("git merge-tree of %s: %w", attestation.ShortHash(oldCommit), err)
	}
	fields := strings.Split(string(out), "\x00")
	if code != 0 && code != 1 || len(fields) == 0 || fields[0] == "" {
		return fmt.Errorf("git merge-tree of %s exited %d; the replay cannot be proven", attestation.ShortHash(oldCommit), code)
	}
	replayTree := fields[0]
	wantTree, err := c.g.Text("rev-parse", newCommit+"^{tree}")
	if err != nil {
		return fmt.Errorf("read the tree of %s: %w", attestation.ShortHash(newCommit), err)
	}
	if code == 0 {
		if replayTree != wantTree {
			return fmt.Errorf("commit %s differs from its replay of %s (tree %s, replay %s); a rebase may not add, drop or reorder content", attestation.ShortHash(newCommit), attestation.ShortHash(oldCommit), attestation.ShortHash(wantTree), attestation.ShortHash(replayTree))
		}
		return nil
	}
	conflicted := map[string]bool{}
	for _, name := range fields[1:] {
		if name == "" {
			break
		}
		conflicted[name] = true
	}
	diffs, err := c.g.Output("diff-tree", "-r", "--name-only", "-z", "--no-renames", replayTree, wantTree)
	if err != nil {
		return fmt.Errorf("compare the replay of %s with %s: %w", attestation.ShortHash(oldCommit), attestation.ShortHash(newCommit), err)
	}
	for _, name := range strings.Split(string(diffs), "\x00") {
		if name != "" && !conflicted[name] {
			return fmt.Errorf("%s differs from its replay of %s outside the conflict set", name, attestation.ShortHash(oldCommit))
		}
	}
	for name := range conflicted {
		count, err := c.resolutionChoices(replayTree, newCommit, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		res.choices[name] += count
	}
	return nil
}

// resolutionChoices measures how the resolved file in newCommit differs from
// the conflicted file in the replay tree.
func (c laneContext) resolutionChoices(replayTree, newCommit, name string) (int, error) {
	conflicted, err := c.g.Output("cat-file", "blob", replayTree+":"+name)
	if err != nil {
		return 0, fmt.Errorf("cannot read the conflicted file: %w", err)
	}
	resolved, err := c.g.Output("cat-file", "blob", newCommit+":"+name)
	if err != nil {
		return 0, fmt.Errorf("cannot read the resolved file: %w", err)
	}
	markers, err := parseMarkers(string(conflicted))
	if err != nil {
		return 0, err
	}
	resolvedLines := strings.Split(string(resolved), "\n")
	for _, line := range resolvedLines {
		if isMarker(line, "<<<<<<<") || isMarker(line, ">>>>>>>") {
			return 0, fmt.Errorf("conflict markers are still in the resolved file")
		}
	}
	resolutions, err := markers.resolutions(resolvedLines)
	if err != nil {
		return 0, err
	}
	total := 0
	for i, region := range markers.regions {
		count, err := choiceLines(region.ours, region.theirs, resolutions[i])
		if err != nil {
			return 0, err
		}
		total += count
	}
	return total, nil
}
