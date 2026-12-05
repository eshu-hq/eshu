// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package render

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// Route is the HTTP method and path registered by Mount.
const Route = "POST /api/v0/investigation/packet/render"

// MaxBodyBytes bounds the render request body at 1 MiB. Oversize bodies fail
// closed with 413 before decode completes.
const MaxBodyBytes = 1 << 20

// Request carries the already-fetched packet and the wanted format. Format
// defaults to JSON, mirroring packet.ParseInvestigationPacketFormat.
type Request struct {
	Packet packet.InvestigationEvidencePacket `json:"packet"`
	Format string                             `json:"format,omitempty"`
}

// Mount registers ONLY POST /api/v0/investigation/packet/render on mux. A nil
// mux returns an error and registers nothing.
func Mount(mux *http.ServeMux) error {
	if mux == nil {
		return errors.New("render: Mount requires a non-nil mux")
	}
	mux.HandleFunc(Route, ServeHTTP)
	return nil
}

// ServeHTTP renders a client-supplied investigation evidence packet. Unlike query
// routes it returns raw bytes with the format content type rather than an
// envelope: the caller asked for a rendering, not a query answer.
func ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req Request
	if !decodeBody(w, r, &req, MaxBodyBytes) {
		return
	}
	// PacketID is the deterministic identity every built packet carries; an
	// empty one means no packet was supplied, and the renderer would
	// otherwise answer 200 with a rendering of nothing.
	if req.Packet.PacketID == "" {
		refuseMissing(w, r, "packet.packet_id is required")
		return
	}
	format, err := packet.ParseInvestigationPacketFormat(req.Format)
	if err != nil {
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:    querycontract.ErrorCodeInvalidArgument,
			Message: err.Error(),
		})
		return
	}
	raw, err := packet.RenderInvestigationPacket(req.Packet, format)
	if err != nil {
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:    querycontract.ErrorCodeInvalidArgument,
			Message: err.Error(),
		})
		return
	}
	switch format {
	case packet.InvestigationPacketFormatMarkdown:
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	case packet.InvestigationPacketFormatHTML:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			querycontract.WriteErrorEnvelope(w, r, http.StatusRequestEntityTooLarge, &querycontract.ErrorEnvelope{
				Code:    querycontract.ErrorCodeInvalidArgument,
				Message: fmt.Sprintf("request body exceeds %d bytes", maxBytes),
			})
			return false
		}
		msg := fmt.Sprintf("decode request body: %v", err)
		if errors.Is(err, io.EOF) {
			msg = "request body is required"
		}
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:    querycontract.ErrorCodeInvalidArgument,
			Message: msg,
		})
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
			Code:    querycontract.ErrorCodeInvalidArgument,
			Message: "request body must hold one JSON object",
		})
		return false
	}
	return true
}

func refuseMissing(w http.ResponseWriter, r *http.Request, message string) {
	querycontract.WriteErrorEnvelope(w, r, http.StatusBadRequest, &querycontract.ErrorEnvelope{
		Code:    querycontract.ErrorCodeInvalidArgument,
		Message: message,
	})
}
