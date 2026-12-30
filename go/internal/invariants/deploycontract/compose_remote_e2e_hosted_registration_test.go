// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"strings"
	"testing"
)

func TestRemoteE2EComposeJiraUsesJQLEnvReference(t *testing.T) {
	t.Parallel()

	compose := readRemoteE2EComposeSource(t)
	if !strings.Contains(compose, `"jql_env": "ESHU_JIRA_JQL"`) {
		t.Fatal(`docker-compose.remote-e2e.yaml must configure Jira with "jql_env": "ESHU_JIRA_JQL"`)
	}
	if strings.Contains(compose, `"jql": "${ESHU_JIRA_JQL`) {
		t.Fatal("docker-compose.remote-e2e.yaml must not interpolate ESHU_JIRA_JQL directly inside collector JSON")
	}

	doc := readComposeDocument(t, "docker-compose.remote-e2e.yaml")
	service := requireComposeService(t, doc, "collector-jira")
	assertComposeEnv(t, service, "ESHU_JIRA_JQL", "${ESHU_JIRA_JQL:-}")
}
