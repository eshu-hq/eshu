// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func init() {
	discoveryEnvelopeEnricher = enrichDiscoveryEnvelopesFromParser
}

func enrichDiscoveryEnvelopesFromParser(envelopes []facts.Envelope) []facts.Envelope {
	if os.Getenv("ESHU_RELATIONSHIPS_DISABLE_PARSER_ENRICH") == "1" {
		return envelopes
	}
	out := make([]facts.Envelope, len(envelopes))
	copy(out, envelopes)
	for i := range out {
		if out[i].IsTombstone {
			continue
		}
		if out[i].FactKind == "content" {
			continue
		}
		if len(envelopeParsedFileData(out[i])) > 0 {
			continue
		}
		_, filePath, content := envelopeContentIdentity(out[i])
		if strings.TrimSpace(filePath) == "" || strings.TrimSpace(content) == "" {
			continue
		}
		parsed := loadOrRecordParsedFileData(filePath, content)
		if len(parsed) == 0 {
			continue
		}
		payload := clonePayload(out[i].Payload)
		payload["parsed_file_data"] = parsed
		out[i].Payload = payload
	}
	return out
}

func clonePayload(payload map[string]any) map[string]any {
	if payload == nil {
		return map[string]any{}
	}
	cloned := make(map[string]any, len(payload)+1)
	for key, value := range payload {
		cloned[key] = value
	}
	return cloned
}

func loadOrRecordParsedFileData(filePath, content string) map[string]any {
	sum := sha256.Sum256([]byte(filePath + "\n" + content))
	key := hex.EncodeToString(sum[:])[:16]
	fixture := filepath.Join("testdata", "recorded", "parsed_"+key+".fixture.json")
	if data, err := os.ReadFile(fixture); err == nil {
		var payload map[string]any
		if json.Unmarshal(data, &payload) == nil {
			return payload
		}
	}
	bin := os.Getenv("ESHU_PARSE_ONE")
	if bin == "" {
		bin = "/tmp/eshu-parse-one/eshu-parse-one"
	}
	if _, err := os.Stat(bin); err != nil {
		return nil
	}
	tmp, err := os.CreateTemp("", "eshu-rel-parse-*")
	if err != nil {
		return nil
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return nil
	}
	tmp.Close()
	cmd := exec.Command(bin, filePath, tmp.Name())
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var payload map[string]any
	if json.Unmarshal(out, &payload) != nil {
		return nil
	}
	return payload
}
