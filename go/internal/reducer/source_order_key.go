// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// sourceOrderKeyField forwards to [payloadcore.SourceOrderKeyField].
const sourceOrderKeyField = payloadcore.SourceOrderKeyField

// sourceOrderKey forwards to [payloadcore.SourceOrderKey].
func sourceOrderKey(env facts.Envelope) string {
	return payloadcore.SourceOrderKey(env)
}

// preferMaxSourceOrderKey forwards to [payloadcore.PreferMaxSourceOrderKey].
func preferMaxSourceOrderKey(existing, candidate map[string]any) bool {
	return payloadcore.PreferMaxSourceOrderKey(existing, candidate)
}

// stampOwnerLiveness forwards to [payloadcore.StampOwnerLiveness] so the
// root-package CloudResource row builders share the one #12438 stamp writer
// the cloudflare and ec2instance packages call directly.
func stampOwnerLiveness(row map[string]any, env facts.Envelope) {
	payloadcore.StampOwnerLiveness(row, env)
}

// stampOwnerAttributes forwards to [payloadcore.StampOwnerAttributes] so
// CloudResource row builders project the closed non-secret allowlist into
// graph_node_owner.winning_row->'attributes' (#12976).
func stampOwnerAttributes(row map[string]any, resourceType string, rawAttributes any) {
	payloadcore.StampOwnerAttributes(row, resourceType, rawAttributes)
}
