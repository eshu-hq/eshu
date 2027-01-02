// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func readEnvDump(t *testing.T, path string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestProcessRunnerLeaksNoDatastoreCredentialsAndPropagatesTrace(t *testing.T) {
	planted := map[string]string{
		"ESHU_POSTGRES_DSN":     "postgres://leak:leak@db/eshu",
		"NEO4J_PASSWORD":        "leak-neo4j",
		"NEO4J_USERNAME":        "neo4j",
		"ESHU_NEO4J_URI":        "bolt://leak:7687",
		"PGPASSWORD":            "leak-pg",
		"PGHOST":                "leak-host",
		"AWS_SECRET_ACCESS_KEY": "leak-aws",
		"RABBITMQ_URL":          "amqp://leak",
		"TRACEPARENT":           "00-00000000000000000000000000000001-0000000000000001-01",
		"SCRUB_ME":              "scrub",
		"NOT_ALLOWLISTED":       "dropped",
	}
	for k, v := range planted {
		t.Setenv(k, v)
	}
	out := filepath.Join(t.TempDir(), "env.txt")
	runner := helperRunner(t, "env", nil)
	runner.Env = append(runner.Env, helperOutEnv+"="+out)
	runner.KeepEnv = append([]string{"PATH", "SCRUB_ME"}, runner.KeepEnv...)
	runner.ScrubEnv = []string{"SCRUB_ME"}

	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, parent := provider.Tracer("test").Start(context.Background(), "parent")
	defer parent.End()

	rec := &recorder{}
	host := newTestHost(t, runner, allGrants(), rec, func(c *Config) { c.Tracer = provider.Tracer("host") })
	if _, err := host.Run(ctx, testInput()); err != nil {
		t.Fatal(err)
	}
	env := readEnvDump(t, out)
	for name := range planted {
		if name == "TRACEPARENT" {
			continue
		}
		if _, leaked := env[name]; leaked {
			t.Errorf("%s reached the plugin environment", name)
		}
	}
	for name, value := range env {
		if strings.Contains(value, "leak") {
			t.Errorf("%s=%q carries a planted credential value", name, value)
		}
	}
	tp := env["TRACEPARENT"]
	if !strings.Contains(tp, parent.SpanContext().TraceID().String()) {
		t.Fatalf("TRACEPARENT %q does not carry the run's trace id %s", tp, parent.SpanContext().TraceID())
	}
	if strings.Contains(tp, "00000000000000000000000000000001") {
		t.Fatalf("the stale host TRACEPARENT survived: %q", tp)
	}
	if env[helperModeEnv] != "env" {
		t.Fatalf("explicit env entries must still pass: %v", env)
	}
}

func TestProcessRunnerRefusesCredentialNamedEnvAndKeepEntries(t *testing.T) {
	t.Parallel()
	for name, runner := range map[string]ProcessRunner{
		"explicit env": {Command: os.Args[0], Env: []string{"NEO4J_PASSWORD=x"}},
		"keep entry":   {Command: os.Args[0], KeepEnv: []string{"PGPASSWORD"}},
		"no command":   {},
	} {
		rec := &recorder{}
		host := newTestHost(t, runner, allGrants(), rec, nil)
		if _, err := host.Run(context.Background(), testInput()); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
		assertNoWrites(t, rec)
	}
}
