// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localhooks

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Supported client names for ClientSnippet.
const (
	ClientClaude      = "claude"
	ClientCodex       = "codex"
	ClientAntigravity = "antigravity"
)

type jsonMCPConfig struct {
	MCPServers map[string]jsonMCPServer `json:"mcpServers"`
}

type jsonMCPServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// ClientSnippet generates a ready-to-paste zero-Docker stdio MCP client
// configuration snippet for claude, codex, or antigravity.
func ClientSnippet(client string, worktreeRoot string) (string, error) {
	root := strings.TrimSpace(worktreeRoot)
	if root == "" {
		root = "."
	} else {
		root = filepath.Clean(root)
	}

	args := []string{"local", "mcp", "--worktree", root}
	switch strings.ToLower(strings.TrimSpace(client)) {
	case ClientClaude, ClientAntigravity:
		cfg := jsonMCPConfig{
			MCPServers: map[string]jsonMCPServer{
				"eshu-local": {
					Command: "eshu",
					Args:    args,
				},
			},
		}
		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshal %s MCP snippet: %w", client, err)
		}
		return string(raw) + "\n", nil
	case ClientCodex:
		quotedArgs := make([]string, len(args))
		for i, arg := range args {
			quotedArgs[i] = strconv.Quote(arg)
		}
		return fmt.Sprintf(
			"[mcp_servers.eshu_local]\ncommand = %s\nargs = [%s]\n",
			strconv.Quote("eshu"),
			strings.Join(quotedArgs, ", "),
		), nil
	default:
		return "", fmt.Errorf("unsupported MCP client %q (want claude, codex, or antigravity)", client)
	}
}
