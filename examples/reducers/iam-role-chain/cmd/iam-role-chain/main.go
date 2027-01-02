// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command iam-role-chain runs the role-chain closure reducer for one claim
// over reducer-sdk/v1alpha1: one JSON request on stdin, NDJSON frames on
// stdout. It takes no flags, opens no network, and writes no files.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	rolechain "github.com/eshu-hq/eshu/examples/reducers/iam-role-chain"
)

func main() {
	os.Exit(run(context.Background(), os.Stdin, os.Stdout, os.Stderr))
}

// run serves one claim and returns the process exit code.
func run(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := rolechain.Serve(ctx, stdin, stdout); err != nil {
		// Typed SDK errors never echo request data, so this is share-safe.
		fmt.Fprintln(stderr, "iam-role-chain:", err)
		return 1
	}
	return 0
}
