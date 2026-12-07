// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildRepresentativeKubernetesManifest(deployments int) string {
	var b strings.Builder
	b.Grow(deployments * 600)
	for i := 0; i < deployments; i++ {
		if i > 0 {
			b.WriteString("---\n")
		}
		fmt.Fprintf(&b, `apiVersion: apps/v1
kind: Deployment
metadata:
  name: service-%03d
  namespace: prod
  labels:
    app: service-%03d
    tier: backend
    team: platform
spec:
  replicas: 3
  selector:
    matchLabels:
      app: service-%03d
  template:
    metadata:
      labels:
        app: service-%03d
        tier: backend
    spec:
      containers:
        - name: app
          image: ghcr.io/eshu-hq/service-%03d:1.2.3
          ports:
            - containerPort: 8080
          env:
            - name: ENVIRONMENT
              value: prod
            - name: SERVICE_NAME
              value: service-%03d
`, i, i, i, i, i, i)
	}
	return b.String()
}

// BenchmarkParseKubernetesManifestYAML measures Parse() on a realistic
// 400-document (~236 KB) apps/v1 Deployment manifest at k8s/deploy.yaml.
// It guards the single-decode invariant: Ansible detection must inspect the
// already-decoded YAML AST rather than re-decoding non-Ansible YAML files.
func BenchmarkParseKubernetesManifestYAML(b *testing.B) {
	const docCount = 400
	dir := filepath.Join(b.TempDir(), "k8s")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatalf("mkdir k8s: %v", err)
	}
	path := filepath.Join(dir, "deploy.yaml")
	source := buildRepresentativeKubernetesManifest(docCount)
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		b.Fatalf("write k8s/deploy.yaml: %v", err)
	}
	b.SetBytes(int64(len(source)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		payload, err := Parse(path, false, Options{})
		if err != nil {
			b.Fatalf("Parse() error = %v", err)
		}
		if got := len(payload["k8s_resources"].([]map[string]any)); got != docCount {
			b.Fatalf("k8s_resources rows = %d, want %d", got, docCount)
		}
	}
}
