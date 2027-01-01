// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestOCIRunnerArgvIsIsolatedAndDigestPinned(t *testing.T) {
	t.Parallel()
	var gotName string
	var gotArgs []string
	var gotStdin []byte
	runner := OCIRunner{
		Runtime: "podman",
		Image:   testDigest,
		Exec: func(_ context.Context, name string, args []string, stdin []byte, stdout, _ io.Writer) error {
			gotName, gotArgs, gotStdin = name, args, stdin
			_, _ = stdout.Write([]byte("ok"))
			return nil
		},
	}
	var out bytes.Buffer
	if err := runner.Run(context.Background(), []byte(`{"req":1}`), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if gotName != "podman" || string(gotStdin) != `{"req":1}` || out.String() != "ok" {
		t.Fatalf("name=%q stdin=%q out=%q", gotName, gotStdin, out.String())
	}
	joined := " " + strings.Join(gotArgs, " ") + " "
	for _, want := range []string{" --network none ", " --read-only ", " --cap-drop ALL ", " --security-opt no-new-privileges ", " --rm ", " --interactive "} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv %q is missing %q", joined, want)
		}
	}
	if gotArgs[len(gotArgs)-1] != testDigest {
		t.Fatalf("image must be the last arg, got %q", gotArgs[len(gotArgs)-1])
	}
}

func TestOCIRunnerRefusesFloatingTagsAndWeakeningFlags(t *testing.T) {
	t.Parallel()
	noop := func(context.Context, string, []string, []byte, io.Writer, io.Writer) error { return nil }
	cases := map[string]OCIRunner{
		"floating tag":     {Image: "registry.example.test/acme/widgets:latest", Exec: noop},
		"empty image":      {Exec: noop},
		"host network":     {Image: testDigest, Network: "host", Exec: noop},
		"privileged":       {Image: testDigest, ExtraArgs: []string{"--privileged"}, Exec: noop},
		"cap add":          {Image: testDigest, ExtraArgs: []string{"--cap-add=SYS_ADMIN"}, Exec: noop},
		"writable root":    {Image: testDigest, ExtraArgs: []string{"--read-only=false"}, Exec: noop},
		"net alias":        {Image: testDigest, ExtraArgs: []string{"--net=host"}, Exec: noop},
		"env short":        {Image: testDigest, ExtraArgs: []string{"-e", "NEO4J_PASSWORD"}, Exec: noop},
		"env short glued":  {Image: testDigest, ExtraArgs: []string{"-eNEO4J_PASSWORD"}, Exec: noop},
		"env short equals": {Image: testDigest, ExtraArgs: []string{"-e=NEO4J_PASSWORD"}, Exec: noop},
		"env long":         {Image: testDigest, ExtraArgs: []string{"--env", "NEO4J_PASSWORD"}, Exec: noop},
		"env long equals":  {Image: testDigest, ExtraArgs: []string{"--env=NEO4J_PASSWORD"}, Exec: noop},
		"env file":         {Image: testDigest, ExtraArgs: []string{"--env-file", "/etc/secret.env"}, Exec: noop},
		"credential env":   {Image: testDigest, Env: []string{"NEO4J_PASSWORD=x"}, Exec: noop},
		"postgres dsn env": {Image: testDigest, Env: []string{"ESHU_POSTGRES_DSN=postgres://u:p@h/db"}, Exec: noop},
	}
	for name, runner := range cases {
		err := runner.Run(context.Background(), nil, io.Discard, io.Discard)
		if !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}
}

func TestOCIRunnerNeverPassesDatastoreCredentialsFromTheHostEnvironment(t *testing.T) {
	t.Setenv("ESHU_POSTGRES_DSN", "postgres://leak:leak@host/db")
	t.Setenv("NEO4J_PASSWORD", "leak")
	var args []string
	runner := OCIRunner{Image: testDigest, Exec: func(_ context.Context, _ string, a []string, _ []byte, _, _ io.Writer) error {
		args = a
		return nil
	}}
	if err := runner.Run(context.Background(), nil, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "leak") }) {
		t.Fatalf("host credentials leaked into argv: %v", args)
	}
}

func TestCredentialEnvName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"NEO4J_PASSWORD", "NEO4J_URI", "ESHU_NEO4J_BOLT", "ESHU_POSTGRES_DSN", "PGPASSWORD", "PGHOST", "DATABASE_DSN", "API_TOKEN", "AWS_SECRET_ACCESS_KEY", "my_secret", "RABBITMQ_URL"} {
		if !credentialEnvName(name) {
			t.Errorf("%s should be treated as a credential name", name)
		}
	}
	for _, name := range []string{"PATH", "LANG", "TZ", "ESHU_REDUCER_HELPER_MODE", "HOME"} {
		if credentialEnvName(name) {
			t.Errorf("%s should not be treated as a credential name", name)
		}
	}
}
