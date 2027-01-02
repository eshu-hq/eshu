// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build reducer_pilot_oci

package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/runtime/sandbox"
)

// registryImage is the throwaway registry, pinned to the registry:2 index
// digest so CI and local runs pull the same bytes.
const registryImage = "registry:2@sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373"

func docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, errOut.String())
	}
	return strings.TrimSpace(out.String())
}

// dockerQuiet runs a cleanup command and ignores its result.
func dockerQuiet(args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", args...).Run()
}

// recordingExec wraps the real container CLI and keeps every argv.
type recordingExec struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *recordingExec) exec(ctx context.Context, name string, args []string, stdin []byte, stdout, stderr io.Writer) error {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	r.mu.Unlock()
	return sandbox.DefaultOCIExec(ctx, name, args, stdin, stdout, stderr)
}

// pushedPilotImage builds the pilot's Dockerfile, pushes it to a throwaway
// local registry, and returns the registry's repo@sha256 digest reference.
// Docker resolves a digest reference only through a registry manifest, so a
// local image id is not enough. Every image, tag, and the registry container
// are removed on cleanup.
func pushedPilotImage(t *testing.T) string {
	t.Helper()
	run := fmt.Sprintf("%d", time.Now().UnixNano())
	registry := "eshu-pilot-registry-" + run
	docker(t, "run", "-d", "--name", registry, "-p", "127.0.0.1::5000", "--label", "eshu.test=reducer-pilot-oci", registryImage)
	t.Cleanup(func() { dockerQuiet("rm", "-f", "-v", registry) })
	hostPort := docker(t, "port", registry, "5000/tcp")
	port := hostPort[strings.LastIndex(hostPort, ":")+1:]
	repo := "localhost:" + port + "/eshu-pilot-iam-role-chain"
	tag := repo + ":" + run

	docker(t, "build", "--label", "eshu.test=reducer-pilot-oci", "-t", tag, pilotDir(t))
	t.Cleanup(func() { dockerQuiet("rmi", "-f", tag) })
	// The registry accepts pushes a moment after its container starts.
	pushed := false
	for i := 0; i < 30 && !pushed; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		pushed = exec.CommandContext(ctx, "docker", "push", tag).Run() == nil
		cancel()
		if !pushed {
			time.Sleep(time.Second)
		}
	}
	if !pushed {
		t.Fatalf("docker push %s never succeeded", tag)
	}
	var digests []string
	if err := json.Unmarshal([]byte(docker(t, "image", "inspect", "--format", "{{json .RepoDigests}}", tag)), &digests); err != nil {
		t.Fatalf("decode RepoDigests: %v", err)
	}
	for _, d := range digests {
		if strings.HasPrefix(d, repo+"@sha256:") {
			t.Cleanup(func() { dockerQuiet("rmi", "-f", d) })
			return d
		}
	}
	t.Fatalf("no registry digest for %s in %v", repo, digests)
	return ""
}

// TestPilotThroughDigestPinnedOCIRunner builds the pilot image, runs it by its
// registry digest through OCIRunner and the host, and proves the sandbox
// flags, the golden graph for both generations, and that no container is left
// behind.
func TestPilotThroughDigestPinnedOCIRunner(t *testing.T) {
	image := pushedPilotImage(t)
	gen1, gen2 := corpus(t)
	want := pilotGolden(t)
	g := newMemGraph(resourceUIDs(gen1)...)
	rec := &recordingExec{}
	host := newPilotHost(t, extensionhost.OCIRunner{Image: image, Exec: rec.exec}, staticGrants(pilotGrants(t)), g)

	runGeneration(t, host, "gen-1", 1, gen1)
	if got := pluginDigest(t, g); got != want.Gen1Upserts {
		t.Fatalf("graph after gen-1 through OCI = %+v, golden %+v", got, want.Gen1Upserts)
	}
	runGeneration(t, host, "gen-2", 1, gen2)
	if got := pluginDigest(t, g); got != want.Gen2Upserts {
		t.Fatalf("graph after gen-2 through OCI = %+v, golden %+v", got, want.Gen2Upserts)
	}

	if len(rec.calls) != 2 {
		t.Fatalf("container runtime called %d times, want 2", len(rec.calls))
	}
	for _, argv := range rec.calls {
		joined := " " + strings.Join(argv, " ") + " "
		for _, flag := range []string{
			" run --rm ", " --network none ", " --read-only ", " --cap-drop ALL ",
			" --security-opt no-new-privileges ",
		} {
			if !strings.Contains(joined, flag) {
				t.Fatalf("container argv is missing %q: %v", strings.TrimSpace(flag), argv)
			}
		}
		user := argv[slices.Index(argv, "--user")+1]
		if user == "" || strings.HasPrefix(user, "0") || strings.HasPrefix(user, "root") {
			t.Fatalf("container runs as %q, want a non-root uid", user)
		}
		if argv[len(argv)-1] != image {
			t.Fatalf("container image %q, want the digest reference %q", argv[len(argv)-1], image)
		}
		for _, a := range argv {
			if strings.HasPrefix(a, "-v") || strings.HasPrefix(a, "--volume") || strings.HasPrefix(a, "--mount") || a == "--privileged" {
				t.Fatalf("container argv carries %q: %v", a, argv)
			}
		}
	}
	if left := docker(t, "ps", "-a", "-q", "--filter", "ancestor="+image); left != "" {
		t.Fatalf("containers left behind for %s: %s", image, left)
	}
}
