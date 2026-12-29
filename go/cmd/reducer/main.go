// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	appreducer "github.com/eshu-hq/eshu/go/internal/app/reducer"
	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
)

func runMain(args []string, stdout, stderr io.Writer, runFn func(context.Context) error) int {
	if handled, err := buildinfo.PrintVersionFlag(args, stdout, "eshu-reducer"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	if err := runFn(context.Background()); err != nil {
		slog.Error("reducer failed", "error", err)
		return 1
	}
	return 0
}

func main() {
	if code := runMain(os.Args[1:], os.Stdout, os.Stderr, appreducer.Run); code != 0 {
		os.Exit(code)
	}
}
