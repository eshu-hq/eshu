// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"testing"
)

func envOf(pairs ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestEveryAgentExecutableBasenameClassifiesAsAgent(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "codex", "muse", "opencode", "gemini", "agy", "cursor-agent"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			table := chainTable("-zsh", "/opt/some dir/bin/"+name, "/sbin/other")
			got, err := Classify(table, envOf(), 100)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if got.Class != ClassAgent || got.Signal != "ancestor:"+name {
				t.Fatalf("got class=%s signal=%s", got.Class, got.Signal)
			}
			if got.Agent == nil || got.Agent.PID != 101 || got.Agent.Start == "" {
				t.Fatalf("agent ancestor not recorded: %+v", got.Agent)
			}
			if len(got.Markers) != 0 {
				t.Fatalf("no marker is set, got %v", got.Markers)
			}
		})
	}
}

func TestBasenameMatchIsExactAndCaseSensitive(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Claude", "/Applications/Claude.app/Contents/MacOS/Claude", "claude-helper", "my-claude", "node", "CLAUDE", "claude.app"} {
		table := chainTable("-zsh", name)
		got, err := Classify(table, envOf(), 100)
		if err != nil {
			t.Fatalf("Classify(%s): %v", name, err)
		}
		if got.Class != ClassHuman {
			t.Fatalf("%q must not match an agent executable, got %s", name, got.Class)
		}
	}
}

func TestNearestAgentAncestorIsTheOneRecorded(t *testing.T) {
	t.Parallel()
	table := chainTable("-zsh", "codex", "claude")
	got, err := Classify(table, envOf(), 100)
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if got.Agent.Name != "codex" {
		t.Fatalf("nearest agent = %s, want codex", got.Agent.Name)
	}
}

func TestEveryMarkerIsRecordedAsEvidence(t *testing.T) {
	t.Parallel()
	want := []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "AI_AGENT", "MUSE_SESSION_ID", "CODEX_THREAD_ID", "ANTIGRAVITY_CONVERSATION_ID", "GEMINI_CLI", "OPENCODE"}
	got := AgentEnvMarkers()
	if len(got) != len(want) {
		t.Fatalf("markers = %v, want %v", got, want)
	}
	for _, marker := range want {
		t.Run(marker, func(t *testing.T) {
			t.Parallel()
			c, err := Classify(chainTable("-zsh", "claude"), envOf(marker, "1"), 100)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if len(c.Markers) != 1 || c.Markers[0] != marker {
				t.Fatalf("markers = %v, want [%s]", c.Markers, marker)
			}
			if c.Class != ClassAgent {
				t.Fatalf("agent ancestor present, class = %s", c.Class)
			}
		})
	}
	// An empty value is not a marker.
	c, _ := Classify(chainTable("-zsh"), envOf("CLAUDECODE", ""), 100)
	if len(c.Markers) != 0 {
		t.Fatalf("empty marker value counted: %v", c.Markers)
	}
}

func TestMarkersWithNoAgentAncestorAreHumanWithAWarning(t *testing.T) {
	t.Parallel()
	c, err := Classify(chainTable("-zsh", "tmux: server"), envOf("CLAUDECODE", "1", "AI_AGENT", "x"), 100)
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if c.Class != ClassHuman || c.Signal != SignalHumanWithMarker {
		t.Fatalf("class=%s signal=%s, want human/%s", c.Class, c.Signal, SignalHumanWithMarker)
	}
	if len(c.Markers) != 2 {
		t.Fatalf("markers = %v", c.Markers)
	}
}

func TestNoMarkerNoAncestorIsPlainHuman(t *testing.T) {
	t.Parallel()
	c, err := Classify(chainTable("-zsh"), envOf(), 100)
	if err != nil || c.Class != ClassHuman || c.Signal != SignalNoAgentAncestor {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestPSErrorFailsClosedWithoutAClass(t *testing.T) {
	t.Parallel()
	boom := errors.New("ps: not found")
	_, err := Classify(fakeTable{err: boom}, envOf(), 100)
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want wrapped ps failure", err)
	}
}

func TestForceAgentOverrideForcesAgentAndSkipsTheProcessTable(t *testing.T) {
	t.Parallel()
	c, err := Classify(fakeTable{err: errors.New("must not be consulted")}, envOf(ForceAgentEnv, ForceAgentValue), 100)
	if err != nil {
		t.Fatalf("forced class must not need ps: %v", err)
	}
	if c.Class != ClassAgent || c.Signal != SignalForcedAgent {
		t.Fatalf("got class=%s signal=%s", c.Class, c.Signal)
	}
}

func TestOverrideCanNeverProduceAHumanClass(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "0", "false", "human", "no", "1 ", "true"} {
		c, err := Classify(chainTable("-zsh", "claude"), envOf(ForceAgentEnv, value), 100)
		if err != nil {
			t.Fatalf("value %q: %v", value, err)
		}
		if c.Class != ClassAgent {
			t.Fatalf("override value %q turned an agent push into %s", value, c.Class)
		}
	}
}
