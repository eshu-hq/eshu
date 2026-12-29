// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"
)

// CommitRouter serves POST /workflow.v1/CommitClaimFacts for several
// collector instances on one listener. It runs the same envelope gates
// as a lone CommitHandler (method, version, bounded body, strict
// decode, wire contract), reads the producer identity the result echo
// carries at claim.instance_id, and delegates to exactly the handler
// configured for that instance. There is no default route and no
// fallthrough: an echo naming an unconfigured instance fails closed,
// and a refusal from the selected handler is final, so one instance's
// carrier can never be admitted under another instance's manifest,
// grants, or source-system binding.
//
// The handlers map is fixed at construction and CommitHandler state is
// immutable after construction, so a router is safe for concurrent
// dispatch.
type CommitRouter struct {
	handlers map[string]*CommitHandler
}

// NewCommitRouter validates the instance table fail-closed: an empty
// table, a blank instance key, keys that collide after trimming, a nil
// handler, or a handler whose bound instance does not match its key
// would force the router to guess at request time, so none of them ever
// build a router. Keys are trimmed the same way NewCommitHandler trims
// the configured instance id.
func NewCommitRouter(handlers map[string]*CommitHandler) (*CommitRouter, error) {
	if len(handlers) == 0 {
		return nil, errors.New("commit router: at least one instance handler is required")
	}
	table := make(map[string]*CommitHandler, len(handlers))
	for key, handler := range handlers {
		instanceID := strings.TrimSpace(key)
		if instanceID == "" {
			return nil, errors.New("commit router: instance id must not be blank")
		}
		if handler == nil {
			return nil, fmt.Errorf("commit router: handler for instance %q is nil", instanceID)
		}
		if handler.instanceID != instanceID {
			return nil, fmt.Errorf(
				"commit router: handler bound to instance %q cannot serve route %q",
				handler.instanceID, instanceID,
			)
		}
		if _, exists := table[instanceID]; exists {
			return nil, fmt.Errorf("commit router: duplicate instance id %q", instanceID)
		}
		table[instanceID] = handler
	}
	return &CommitRouter{handlers: table}, nil
}

// NewCommitClaimFactsRouterMux mounts one router on the protocol route,
// exactly like NewCommitClaimFactsMux mounts a single handler: the
// method comes from the route table, so a non-POST forward answers 405
// before the router runs.
func NewCommitClaimFactsRouterMux(router *CommitRouter) *http.ServeMux {
	mux := http.NewServeMux()
	route, ok := workflowv1.RouteFor(workflowv1.OpCommitClaimFacts)
	pattern := http.MethodPost + " " + CommitClaimFactsRoutePath()
	if ok {
		pattern = string(route.Method) + " " + route.Path
	}
	mux.Handle(pattern, router)
	return mux
}

// commitResultInstanceProbe is the minimal read of the opaque result
// the router needs for dispatch: the producer identity at
// claim.instance_id. It deliberately decodes nothing else; the
// selected handler runs the full strict result decode and admission
// stack, including the independent echo-vs-configured-instance match,
// so a probe that lies still fails closed there.
type commitResultInstanceProbe struct {
	Claim struct {
		InstanceID string `json:"instance_id"`
	} `json:"claim"`
}

// ServeHTTP implements the multi-instance commit endpoint. The order
// matches CommitHandler: envelope gates first (shared preamble), then
// instance extraction, then the selected handler's admission and
// fenced commit. A result echo without a usable claim.instance_id —
// blank, or result JSON the probe cannot decode — is a malformed
// commit and answers 400 with workflowv1.CodeInvalid. An echo naming
// an instance this listener never configured answers 403 with
// workflowv1.CodeInvalid: workflow.v1 defines no forbidden code and
// an undefined code must never cross the wire, so the stable code
// stays CodeInvalid (the same terminal-invalid code the handler uses
// for identity mismatches) while the 403 status carries the
// fail-closed routing refusal. Neither refusal probes an epoch or
// commits a byte.
func (r *CommitRouter) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	wire, ok := decodeValidatedCommitRequest(writer, request)
	if !ok {
		return
	}
	var probe commitResultInstanceProbe
	if err := json.Unmarshal(wire.ResultJSON, &probe); err != nil {
		writeCommitError(writer, http.StatusBadRequest, workflowv1.CodeInvalid,
			"commit result claim.instance_id is required")
		return
	}
	instanceID := strings.TrimSpace(probe.Claim.InstanceID)
	if instanceID == "" {
		writeCommitError(writer, http.StatusBadRequest, workflowv1.CodeInvalid,
			"commit result claim.instance_id is required")
		return
	}
	handler, known := r.handlers[instanceID]
	if !known {
		writeCommitError(writer, http.StatusForbidden, workflowv1.CodeInvalid,
			"commit result instance is not served by this listener")
		return
	}
	handler.serveValidated(writer, request, wire)
}
