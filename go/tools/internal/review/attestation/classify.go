// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	_ "embed"
	"fmt"
	"strings"
)

// Class says who is pushing.
type Class string

const (
	// ClassAgent is a push with an agent harness executable in its ancestry.
	ClassAgent Class = "agent"
	// ClassHuman is every other push.
	ClassHuman Class = "human"
)

// Signals name what decided a class. They are logged verbatim.
const (
	// SignalNoAgentAncestor is a human push with no marker set.
	SignalNoAgentAncestor = "no-agent-ancestor"
	// SignalHumanWithMarker is a human push although an agent marker is set,
	// for example a pane started from inside an agent session.
	SignalHumanWithMarker = "human_with_marker"
	// SignalForcedAgent is the test-only override that forces the agent class.
	SignalForcedAgent = "forced-agent"
	// SignalProcessError is logged when the process table could not be read.
	SignalProcessError = "process-table-error"
)

const (
	// ForceAgentEnv names the test-only override variable.
	ForceAgentEnv = "ESHU_REVIEW_ATTEST_FORCE_AGENT"
	// ForceAgentValue is the one value that triggers the override. The override
	// can only make a push stricter: no value ever produces a human class.
	ForceAgentValue = "1"
)

// agentExecutablesFile is the one list of agent harness basenames. The shell
// fallback in scripts/lib/common/review-attest-fallback.sh reads the same file, so the
// two ancestry walks cannot disagree about who counts as an agent.
//
//go:embed agent-executables.txt
var agentExecutablesFile string

// agentExecutables are the exact, case-sensitive basenames of the supported
// agent harness executables, parsed from agentExecutablesFile: one name per
// line, blank lines and lines starting with # ignored.
var agentExecutables = parseAgentExecutables(agentExecutablesFile)

func parseAgentExecutables(text string) []string {
	var names []string
	for _, line := range strings.Split(text, "\n") {
		if line != "" && !strings.HasPrefix(line, "#") {
			names = append(names, line)
		}
	}
	return names
}

// agentEnvMarkers are the environment variables agent harnesses set. They are
// evidence only: a tmux server started inside an agent session hands every
// pane the markers, including the owner's, so they never decide the class.
var agentEnvMarkers = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_SESSION_ID",
	"AI_AGENT",
	"MUSE_SESSION_ID",
	"CODEX_THREAD_ID",
	"ANTIGRAVITY_CONVERSATION_ID",
	"GEMINI_CLI",
	"OPENCODE",
}

// AgentEnvMarkers returns the marker variable names, in a stable order.
func AgentEnvMarkers() []string { return append([]string(nil), agentEnvMarkers...) }

// AgentExecutables returns the agent harness basenames the ancestry walk
// matches, in a stable order.
func AgentExecutables() []string { return append([]string(nil), agentExecutables...) }

// Classification is the decision about who pushes and the evidence behind it.
type Classification struct {
	Class  Class
	Signal string
	// Markers lists the agent marker variables that are set and non-empty.
	Markers []string
	// Chain is the process ancestry walked, innermost first. It is empty when
	// the override forced the class.
	Chain []Ancestor
	// Agent is the nearest agent ancestor, when one matched.
	Agent *Ancestor
}

// Classify walks the ancestry of startPID. A known agent executable anywhere in
// the chain makes an agent push. A failure to read the process table is an
// error, never a class: the caller refuses the push.
func Classify(table ProcessTable, getenv func(string) string, startPID int) (Classification, error) {
	var markers []string
	for _, marker := range agentEnvMarkers {
		if getenv(marker) != "" {
			markers = append(markers, marker)
		}
	}
	if getenv(ForceAgentEnv) == ForceAgentValue {
		return Classification{Class: ClassAgent, Signal: SignalForcedAgent, Markers: markers}, nil
	}
	chain, err := Ancestry(table, startPID)
	if err != nil {
		return Classification{}, fmt.Errorf("classify push: %w", err)
	}
	for i := range chain {
		if IsAgentExecutable(chain[i].Name) {
			return Classification{
				Class:   ClassAgent,
				Signal:  "ancestor:" + chain[i].Name,
				Markers: markers,
				Chain:   chain,
				Agent:   &chain[i],
			}, nil
		}
	}
	signal := SignalNoAgentAncestor
	if len(markers) > 0 {
		signal = SignalHumanWithMarker
	}
	return Classification{Class: ClassHuman, Signal: signal, Markers: markers, Chain: chain}, nil
}

// IsAgentExecutable reports whether name is exactly one of the agent harness
// executable basenames in agent-executables.txt (case-sensitive, no folding).
func IsAgentExecutable(name string) bool {
	for _, candidate := range agentExecutables {
		if name == candidate {
			return true
		}
	}
	return false
}
