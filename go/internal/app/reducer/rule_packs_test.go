// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestLoadRulePacksEmptyBundleLoadsNothing(t *testing.T) {
	packs, undo, err := loadRulePacksFrom(func(string) string { return "" }, fstest.MapFS{})
	if undo != nil {
		t.Cleanup(undo)
	}
	if err != nil || len(packs) != 0 {
		t.Fatalf("packs=%v err=%v", packs, err)
	}
}

func TestLoadRulePacksExternalDirRegistersDomainBeforeClaimDomainParse(t *testing.T) {
	data, err := os.ReadFile("../../correlation/pack/testdata/aws/s3_logs_to.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := p.Digest()
	dir := t.TempDir()
	manifest := fmt.Sprintf(`api_version: rule-pack-manifest/v1
packs:
  - file: p.yaml
    digest: %q
    domain: rp_app_loader_test
    worker_lane: reducer-cloud-infra
    grants: {labels: [CloudResource], edge_types: [LOGS_TO]}
    edges:
      LOGS_TO: {source_label: CloudResource, source_key: uid, target_label: CloudResource, target_key: uid}
`, digest)
	for name, body := range map[string][]byte{"p.yaml": data, "manifest.yaml": []byte(manifest)} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := reducercontract.ParseDomain("rp_app_loader_test"); err == nil {
		t.Fatal("domain known before the pack loaded")
	}
	getenv := func(k string) string {
		if k == rulePackDirEnv {
			return dir
		}
		return ""
	}
	packs, undo, err := loadRulePacksFrom(getenv, fstest.MapFS{})
	if undo != nil {
		t.Cleanup(undo)
	}
	if err != nil || len(packs) != 1 {
		t.Fatalf("packs=%v err=%v", packs, err)
	}
	if _, err := reducercontract.ParseDomain("rp_app_loader_test"); err != nil {
		t.Fatalf("registered pack domain rejected: %v", err)
	}
	if _, err := reducercontract.ParseDomain("rp_never_registered"); err == nil {
		t.Fatal("an unregistered domain must still fail validation")
	}
}

func TestLoadRulePacksFailsClosedOnBadExternalDir(t *testing.T) {
	getenv := func(string) string { return filepath.Join(t.TempDir(), "missing") }
	if _, _, err := loadRulePacksFrom(getenv, fstest.MapFS{}); err == nil {
		t.Fatal("missing external directory accepted")
	}
}
