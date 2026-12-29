// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"io"
)

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: ci-gates <select|run|await|queue-select|contexts|audit-scripts|validate|uncovered|layers|fragments|compare|review-attest|reuse|pr-plan|generate-leaf-filters|parser-relationship-kit|telemetry-coverage|telemetry-registry|pre-enqueue-check> [flags]")
	_, _ = fmt.Fprintln(w, "  select    --registry <path> --tier <tier> [--base <ref>] [--paths-from <file|->] [--category <list>] [--explain] [--json]")
	_, _ = fmt.Fprintln(w, "  run       --registry <path> --tier <tier> [--base <ref>] [--paths-from <file|->] [--category <list>] [--repo-root <path>]")
	_, _ = fmt.Fprintln(w, "  await     --registry <path> --repo-root <path> --repo <owner/name> --pr <number> --head-sha <sha> [--poll-interval 30s] [--timeout 55m]")
	_, _ = fmt.Fprintln(w, "  queue-select --registry <path> [--trusted-registry <path>] --repo-root <path> --repo <owner/name> --base-ref <branch> --merge-group-branch <branch> --head-sha <sha> --workflow <file> [--job <name>]")
	_, _ = fmt.Fprintln(w, "  contexts  --registry <path> [--json]")
	_, _ = fmt.Fprintln(w, "  audit-scripts --registry <path> --repo-root <path> [--unreferenced-only] [--json]")
	_, _ = fmt.Fprintln(w, "  validate  --registry <path> --repo-root <path> [--drift]")
	_, _ = fmt.Fprintln(w, "  uncovered --registry <path> --category <list> --tier <tier> [--base <ref>] [--paths-from <file|->]")
	_, _ = fmt.Fprintln(w, "  layers    --registry <path>")
	_, _ = fmt.Fprintln(w, "  fragments --registry <path>   (validated paths, one per line; empty for flat registries)")
	_, _ = fmt.Fprintln(w, "  compare   --left <path> --right <path>   (normalized registry content)")
	_, _ = fmt.Fprintln(w, "  review-attest <capture|verify> [--base <ref>] [--claims-file <path>] [--review-packet <path>] [--verdict <path>] [--receipt <path>]   (defaults: <git-dir>/eshu-review/<branch>/)")
	_, _ = fmt.Fprintln(w, "  review-attest pre-push [--repo-root <path>] <remote-name> <remote-url>   (git pre-push stdin; agent pushes need a receipt, a lane or an owner order)")
	_, _ = fmt.Fprintln(w, "  review-attest owner-order --branch <branch> --note \"<order>\" [--repo-root <path>]   (owner's terminal mint of one push order; refuses an agent ancestor)")
	_, _ = fmt.Fprintln(w, "  pr-plan  --registry <trusted-path> --repo-root <trusted-root> --repo <owner/name> --pr <number> --head-sha <sha>  (JSON schema v1)")
	_, _ = fmt.Fprintln(w, "  reuse     --registry <path> --repo <owner/name> --pr <number> --head-sha <sha>")
	_, _ = fmt.Fprintln(w, "  generate-leaf-filters --repo-root <path>")
	_, _ = fmt.Fprintln(w, "  parser-relationship-kit [--repo-root <path>] [--base <ref>]")
	_, _ = fmt.Fprintln(w, "  telemetry-coverage [--repo-root <path>] [--base <ref>]")
	_, _ = fmt.Fprintln(w, "  telemetry-registry [--repo-root <path>] [--output <path>] [--write|--check]")
	_, _ = fmt.Fprintln(w, "  pre-enqueue-check [--repo-root <path>] [--dispositioned <context>=<issue-or-reason>]... <pr-number> <expected-head-sha>")
}
