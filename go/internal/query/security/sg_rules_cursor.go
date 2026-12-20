// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	sgRuleCursorVersion   = 1
	sgRuleCursorMaxLength = 4096
)

var errBadSGRuleCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

type sgRuleKeyset struct {
	SecurityGroupUID string
	Direction        string
	RuleUID          string
}

type sgRuleCursor struct {
	Version          int    `json:"v"`
	FilterDigest     string `json:"f"`
	SecurityGroupUID string `json:"sg"`
	Direction        string `json:"d"`
	RuleUID          string `json:"r"`
}

func sgRuleFilterDigest(f SGRulesFilters) string {
	boolStr := func(b *bool) string {
		if b == nil {
			return ""
		}
		return fmt.Sprint(*b)
	}
	portStr := ""
	if f.Port != nil {
		portStr = fmt.Sprint(*f.Port)
	}
	parts := []string{f.AccountID, f.Region, f.VPCID, f.SecurityGroupID, f.SecurityGroupName,
		f.Direction, f.Protocol, portStr, f.PeerKind, boolStr(f.PublicOnly), boolStr(f.IsPublic),
		f.ExposureClass, f.CIDRScope}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeSGRuleCursor(f SGRulesFilters, k sgRuleKeyset) (string, error) {
	raw, err := json.Marshal(sgRuleCursor{
		Version: sgRuleCursorVersion, FilterDigest: sgRuleFilterDigest(f),
		SecurityGroupUID: k.SecurityGroupUID, Direction: k.Direction, RuleUID: k.RuleUID,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > sgRuleCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), sgRuleCursorMaxLength)
	}
	return token, nil
}

func decodeSGRuleCursor(token string, f SGRulesFilters) (*sgRuleKeyset, error) {
	if token == "" || len(token) > sgRuleCursorMaxLength {
		return nil, errBadSGRuleCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadSGRuleCursor
	}
	var c sgRuleCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, errBadSGRuleCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadSGRuleCursor
	}
	if c.Version != sgRuleCursorVersion || c.SecurityGroupUID == "" || c.RuleUID == "" ||
		(c.Direction != "ingress" && c.Direction != "egress") ||
		c.FilterDigest != sgRuleFilterDigest(f) {
		return nil, errBadSGRuleCursor
	}
	return &sgRuleKeyset{SecurityGroupUID: c.SecurityGroupUID, Direction: c.Direction, RuleUID: c.RuleUID}, nil
}

// sgRuleAfterCursor reports whether item sorts strictly after the cursor key
// in the deterministic (security_group_uid, direction, rule_uid) order.
func sgRuleAfterCursor(item SGRuleItem, k *sgRuleKeyset) bool {
	if item.SecurityGroupUID != k.SecurityGroupUID {
		return item.SecurityGroupUID > k.SecurityGroupUID
	}
	if item.Direction != k.Direction {
		return item.Direction > k.Direction
	}
	return item.RuleUID > k.RuleUID
}
