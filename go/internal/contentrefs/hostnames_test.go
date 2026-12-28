// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentrefs

import (
	"reflect"
	"testing"
)

func TestHostnamesRejectsDottedConfigKeysAndFieldPaths(t *testing.T) {
	t.Parallel()

	got := Hostnames(`
base_url: "https://sample-service-api.qa.example.test/v1"
public_url: "https://portal.example/status"
compound: "https://gateway.example/status", "settings.retry.count"
hostname: "app.config.retry.count"
endpoint: "fixture.response.body.items.id"
url: "search.fields.title.keyword"
host: "catalog.service"
`)
	want := []string{"gateway.example", "portal.example", "sample-service-api.qa.example.test"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Hostnames() = %#v, want %#v", got, want)
	}
}

func TestHostnamesAcceptsPublicIDAndNameTLDs(t *testing.T) {
	t.Parallel()

	got := Hostnames(`
host: "portal.id"
hostname: "directory.name"
`)
	want := []string{"directory.name", "portal.id"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Hostnames() = %#v, want %#v", got, want)
	}
}

func TestHostnameCandidatesClassifyRejectedAndAmbiguousEvidence(t *testing.T) {
	t.Parallel()

	got := HostnameCandidates(`
base_url: "https://sample-service-api.qa.example.test/v1"
public_url: "https://portal.example/status"
compound: "https://gateway.example/status", "settings.retry.count"
hostname: "app.config.retry.count"
endpoint: "fixture.response.body.items.id"
url: "search.fields.title.keyword"
host: "catalog.service"
`)
	want := []HostnameCandidate{
		{
			Value:          "app.config.retry.count",
			Classification: "rejected_config_key",
			Reason:         "dotted_config_key",
		},
		{
			Value:          "catalog.service",
			Classification: "ambiguous",
			Reason:         "two_label_hostname_candidate",
		},
		{
			Value:          "fixture.response.body.items.id",
			Classification: "rejected_field_path",
			Reason:         "dotted_field_path",
		},
		{
			Value:          "gateway.example",
			Classification: "exact_hostname",
			Reason:         "url_hostname_reference",
		},
		{
			Value:          "portal.example",
			Classification: "exact_hostname",
			Reason:         "url_hostname_reference",
		},
		{
			Value:          "sample-service-api.qa.example.test",
			Classification: "exact_hostname",
			Reason:         "url_hostname_reference",
		},
		{
			Value:          "search.fields.title.keyword",
			Classification: "rejected_field_path",
			Reason:         "dotted_field_path",
		},
		{
			Value:          "settings.retry.count",
			Classification: "rejected_config_key",
			Reason:         "dotted_config_key",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("HostnameCandidates() = %#v, want %#v", got, want)
	}
}

func TestHostnameClassificationFiltering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		content            string
		wantHostnames      []string
		wantClassification string
		wantReason         string
		wantCandidateValue string
	}{
		// Positive real public endpoints: with and without https://, multi-label and 2-label.
		{
			name:               "positive multi-label https endpoint",
			content:            `url: "https://api.payments.company.com/v1/charges"`,
			wantHostnames:      []string{"api.payments.company.com"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "api.payments.company.com",
		},
		{
			name:               "positive multi-label bare host io",
			content:            `host: "service.prod.example-corp.io"`,
			wantHostnames:      []string{"service.prod.example-corp.io"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "service.prod.example-corp.io",
		},
		{
			name:               "positive multi-label bare host dev",
			content:            `hostname: "login.my-app.dev"`,
			wantHostnames:      []string{"login.my-app.dev"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "login.my-app.dev",
		},
		{
			name:               "positive multi-label bare host org",
			content:            `host: "status.company.org"`,
			wantHostnames:      []string{"status.company.org"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "status.company.org",
		},
		{
			name:               "positive multi-label bare host net",
			content:            `host: "app.service.net"`,
			wantHostnames:      []string{"app.service.net"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "app.service.net",
		},
		{
			name:               "positive multi-label ccTLD co.uk",
			content:            `host: "my.svc.co.uk"`,
			wantHostnames:      []string{"my.svc.co.uk"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "my.svc.co.uk",
		},
		{
			name:               "positive multi-label internal local",
			content:            `host: "api.internal.local"`,
			wantHostnames:      []string{"api.internal.local"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "api.internal.local",
		},
		{
			name:               "positive two-label https endpoint",
			content:            `public_url: "https://payments-corp.com/health"`,
			wantHostnames:      []string{"payments-corp.com"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "payments-corp.com",
		},
		{
			name:               "positive two-label https dev domain",
			content:            `origin: "https://my-app.dev"`,
			wantHostnames:      []string{"my-app.dev"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "my-app.dev",
		},
		{
			name:               "positive real domain with plugins subdomain",
			content:            `host: "plugins.company.com"`,
			wantHostnames:      []string{"plugins.company.com"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "plugins.company.com",
		},
		{
			name:               "positive real domain containing example prefix",
			content:            `url: "https://api.myexample.com/v1"`,
			wantHostnames:      []string{"api.myexample.com"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "api.myexample.com",
		},
		{
			name:               "positive real domain with github subdomain under company",
			content:            `url: "https://github.company.com/org/repo"`,
			wantHostnames:      []string{"github.company.com"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "github.company.com",
		},
		{
			name:               "positive https url using run gTLD",
			content:            `url: "https://service.my-app.run/v1"`,
			wantHostnames:      []string{"service.my-app.run"},
			wantClassification: "exact_hostname",
			wantReason:         "url_hostname_reference",
			wantCandidateValue: "service.my-app.run",
		},

		// Negative documentation/example/reference URLs and subdomains.
		{
			name:               "negative stackoverflow url",
			content:            `// See https://stackoverflow.com/questions/12345/parse-hostname`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "stackoverflow.com",
		},
		{
			name:               "negative stackoverflow subdomain url",
			content:            `// See https://www.stackoverflow.com/questions/67890`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "www.stackoverflow.com",
		},
		{
			name:               "negative github url",
			content:            `url: "https://github.com/org/repo"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "github.com",
		},
		{
			name:               "negative github docs subdomain url",
			content:            `// Docs: https://docs.github.com/en/actions/using-workflows`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "docs.github.com",
		},
		{
			name:               "negative semver url",
			content:            `// Follow https://semver.org/`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "semver.org",
		},
		{
			name:               "negative regexr url",
			content:            `// Test regex at https://regexr.com/3abc`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "regexr.com",
		},
		{
			name:               "negative example.com url",
			content:            `base_url: "https://example.com/api"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "example.com",
		},
		{
			name:               "negative example.com subdomain url",
			content:            `base_url: "https://sub.example.com/api"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "sub.example.com",
		},
		{
			name:               "negative example.org subdomain url",
			content:            `endpoint: "https://api.example.org/v1"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "api.example.org",
		},
		{
			name:               "negative example.net bare host",
			content:            `host: "api.example.net"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_reference_domain",
			wantReason:         "non_service_reference_domain",
			wantCandidateValue: "api.example.net",
		},

		// Negative code member expressions.
		{
			name:               "negative hapi plugins config get",
			content:            `url: server.plugins.config.get('service_url')`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "server.plugins.config.get",
		},
		{
			name:               "negative app plugins auth set",
			content:            `endpoint: app.plugins.auth.set('token')`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "app.plugins.auth.set",
		},
		{
			name:               "negative two-label config get",
			content:            `base_url = config.get('base_url')`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "config.get",
		},
		{
			name:               "negative member expression with plugins object segment",
			content:            `host: server.plugins.routes`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "server.plugins.routes",
		},
		{
			name:               "negative member expression with method terminal send",
			content:            `endpoint: client.http.transport.send`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "client.http.transport.send",
		},
		{
			name:               "negative scheme-prefixed code member expression",
			content:            `url: "https://server.plugins.config.get/v1"`,
			wantHostnames:      []string{},
			wantClassification: "rejected_field_path",
			wantReason:         "code_member_expression",
			wantCandidateValue: "server.plugins.config.get",
		},
		{
			name:               "positive bare host on delegated .run TLD",
			content:            `host: "service.my-app.run"`,
			wantHostnames:      []string{"service.my-app.run"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "service.my-app.run",
		},
		{
			name:               "positive bare host on delegated .post TLD",
			content:            `host: "mail.service.post"`,
			wantHostnames:      []string{"mail.service.post"},
			wantClassification: "exact_hostname",
			wantReason:         "hostname_key_reference",
			wantCandidateValue: "mail.service.post",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			gotHostnames := Hostnames(tc.content)
			if !reflect.DeepEqual(gotHostnames, tc.wantHostnames) {
				t.Errorf("Hostnames(%q) = %#v, want %#v", tc.content, gotHostnames, tc.wantHostnames)
			}

			gotCandidates := HostnameCandidates(tc.content)
			wantCandidate := HostnameCandidate{
				Value:          tc.wantCandidateValue,
				Classification: tc.wantClassification,
				Reason:         tc.wantReason,
			}
			if !reflect.DeepEqual(gotCandidates, []HostnameCandidate{wantCandidate}) {
				t.Errorf("HostnameCandidates(%q) = %#v, want %#v", tc.content, gotCandidates, []HostnameCandidate{wantCandidate})
			}
		})
	}
}

func TestHostnamesCompoundLineSeparatesMemberExpressionFromRealURL(t *testing.T) {
	t.Parallel()

	content := `url = server.plugins.config.get('base_url') || 'https://api.payments.company.com/v1'`
	if got, want := Hostnames(content), []string{"api.payments.company.com"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Hostnames() = %#v, want %#v", got, want)
	}
	wantCandidates := []HostnameCandidate{
		{
			Value:          "api.payments.company.com",
			Classification: "exact_hostname",
			Reason:         "url_hostname_reference",
		},
		{
			Value:          "server.plugins.config.get",
			Classification: "rejected_field_path",
			Reason:         "code_member_expression",
		},
	}
	if got := HostnameCandidates(content); !reflect.DeepEqual(got, wantCandidates) {
		t.Fatalf("HostnameCandidates() = %#v, want %#v", got, wantCandidates)
	}
}
