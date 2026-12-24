// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queue

import sdkqueue "github.com/eshu-hq/eshu-sdk/runtimecontract/status/queue"

// Blockage aliases sdkqueue.Blockage for core callers.
type Blockage = sdkqueue.Blockage

// FailureSnapshot aliases sdkqueue.FailureSnapshot for core callers.
type FailureSnapshot = sdkqueue.FailureSnapshot

// Variables and functions aliasing sdkqueue for core callers.
var (
	CloneBlockages      = sdkqueue.CloneBlockages
	CloneFailure        = sdkqueue.CloneFailure
	FailureText         = sdkqueue.FailureText
	RenderBlockageLines = sdkqueue.RenderBlockageLines
)
