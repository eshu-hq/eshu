// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformschema

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func fixtureSchemaPath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "tests", "fixtures", "schemas", "test_aws_provider_schema.json")
}

func TestLoadProviderSchemaLoadsFixture(t *testing.T) {
	schema, err := LoadProviderSchema(fixtureSchemaPath(t))
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}
	if got, want := schema.ProviderName, "aws"; got != want {
		t.Fatalf("ProviderName = %q, want %q", got, want)
	}
	if got, want := schema.FormatVersion, "1.0"; got != want {
		t.Fatalf("FormatVersion = %q, want %q", got, want)
	}
}

func TestLoadProviderSchemaReturnsResourceTypes(t *testing.T) {
	schema, err := LoadProviderSchema(fixtureSchemaPath(t))
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}

	for _, resourceType := range []string{
		"aws_lambda_function",
		"aws_vpc",
		"aws_wafv2_web_acl",
	} {
		if _, ok := schema.ResourceTypes[resourceType]; !ok {
			t.Fatalf("ResourceTypes missing %q", resourceType)
		}
	}
}

func TestLoadProviderSchemaReturnsResourceCount(t *testing.T) {
	schema, err := LoadProviderSchema(fixtureSchemaPath(t))
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}
	if got, want := schema.ResourceCount(), 6; got != want {
		t.Fatalf("ResourceCount() = %d, want %d", got, want)
	}
}

func TestLoadProviderSchemaHandlesMultipleProviders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "multi-provider-schema.json")
	content := []byte(`{
  "format_version": "1.0",
  "provider_schemas": {
    "registry.terraform.io/hashicorp/google": {
      "resource_schemas": {
        "google_storage_bucket": {
          "block": {
            "attributes": {
              "name": {"type": "string"}
            }
          }
        }
      }
    },
    "registry.terraform.io/hashicorp/aws": {
      "resource_schemas": {
        "aws_s3_bucket": {
          "block": {
            "attributes": {
              "bucket": {"type": "string"}
            }
          }
        }
      }
    }
  }
}`)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}

	schema, err := LoadProviderSchema(path)
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}

	assertStringSliceEqual(t, schema.ProviderKeys, []string{
		"registry.terraform.io/hashicorp/aws",
		"registry.terraform.io/hashicorp/google",
	})
	if got, want := schema.ProviderName, "aws"; got != want {
		t.Fatalf("ProviderName = %q, want %q", got, want)
	}
	if got, want := schema.ResourceCount(), 2; got != want {
		t.Fatalf("ResourceCount() = %d, want %d", got, want)
	}

	for providerKey, resourceType := range map[string]string{
		"registry.terraform.io/hashicorp/aws":    "aws_s3_bucket",
		"registry.terraform.io/hashicorp/google": "google_storage_bucket",
	} {
		providerResources, ok := schema.ProviderResourceTypes[providerKey]
		if !ok {
			t.Fatalf("ProviderResourceTypes missing %q", providerKey)
		}
		if _, ok := providerResources[resourceType]; !ok {
			t.Fatalf("ProviderResourceTypes[%q] missing %q", providerKey, resourceType)
		}
		if _, ok := schema.ResourceTypes[resourceType]; !ok {
			t.Fatalf("ResourceTypes missing %q", resourceType)
		}
	}
}

func TestLoadProviderSchemaReturnsNilForMissingFile(t *testing.T) {
	schema, err := LoadProviderSchema(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchema() = %#v, want nil", schema)
	}
}

func TestLoadProviderSchemaReturnsParsedAttributes(t *testing.T) {
	schema, err := LoadProviderSchema(fixtureSchemaPath(t))
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}

	attrs := schema.ResourceTypes["aws_lambda_function"]
	functionName, ok := attrs["function_name"]
	if !ok {
		t.Fatal("function_name attribute missing")
	}
	if got, want := functionName.Type, "string"; got != want {
		t.Fatalf("function_name.Type = %#v, want %#v", got, want)
	}
}

func TestLoadProviderSchemaSupportsGzip(t *testing.T) {
	sourcePath := fixtureSchemaPath(t)
	content, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", sourcePath, err)
	}

	gzPath := filepath.Join(t.TempDir(), "schema.json.gz")
	file, err := os.Create(gzPath)
	if err != nil {
		t.Fatalf("Create(%q) error = %v", gzPath, err)
	}
	gzipWriter := gzip.NewWriter(file)
	if _, err := gzipWriter.Write(content); err != nil {
		t.Fatalf("gzip.Write() error = %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("gzip.Close() error = %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("file.Close() error = %v", err)
	}

	schema, err := LoadProviderSchema(gzPath)
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}
	if got, want := schema.ProviderName, "aws"; got != want {
		t.Fatalf("ProviderName = %q, want %q", got, want)
	}
}

func TestLoadProviderSchemaReturnsErrorForMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}

	schema, err := LoadProviderSchema(path)
	if err == nil {
		t.Fatalf("LoadProviderSchema() error = nil, want wrapped JSON syntax error")
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("LoadProviderSchema() error = %v, want *json.SyntaxError", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchema() = %#v, want nil", schema)
	}
}

func TestLoadProviderSchemaReturnsErrorForMalformedGzip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.json.gz")
	if err := os.WriteFile(path, []byte("not-gzip-content"), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}

	schema, err := LoadProviderSchema(path)
	if err == nil {
		t.Fatalf("LoadProviderSchema() error = nil, want wrapped gzip error")
	}
	if !errors.Is(err, gzip.ErrHeader) {
		t.Fatalf("LoadProviderSchema() error = %v, want gzip.ErrHeader", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchema() = %#v, want nil", schema)
	}
}

func TestLoadProviderSchemaMergesMetadataNestedAttributes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata-schema.json")
	content := []byte(`{
  "format_version": "1.0",
  "provider_schemas": {
    "registry.terraform.io/hashicorp/kubernetes": {
      "resource_schemas": {
        "kubernetes_namespace_v1": {
          "block": {
            "attributes": {
              "wait_for_default_service_account": {"type": "bool"}
            },
            "block_types": {
              "metadata": {
                "block": {
                  "attributes": {
                    "name": {"type": "string"}
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}

	schema, err := LoadProviderSchema(path)
	if err != nil {
		t.Fatalf("LoadProviderSchema() error = %v", err)
	}
	if schema == nil {
		t.Fatal("LoadProviderSchema() = nil, want schema")
	}

	attrs := schema.ResourceTypes["kubernetes_namespace_v1"]
	if _, ok := attrs["name"]; !ok {
		t.Fatalf("merged metadata attributes missing name: %#v", attrs)
	}
}

func TestLoadProviderSchemaFromFSLoadsEmbeddedSchemas(t *testing.T) {
	embedded := EmbeddedSchemasFS()
	entries, err := fs.ReadDir(embedded, ".")
	if err != nil {
		t.Fatalf("fs.ReadDir(EmbeddedSchemasFS()) error = %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("EmbeddedSchemasFS() returned no entries")
	}

	loaded := 0
	totalResources := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		schema, err := LoadProviderSchemaFromFS(embedded, entry.Name())
		if err != nil {
			t.Fatalf("LoadProviderSchemaFromFS(%q) error = %v", entry.Name(), err)
		}
		if schema == nil || schema.ProviderName == "" {
			t.Fatalf("LoadProviderSchemaFromFS(%q) returned invalid schema: %#v", entry.Name(), schema)
		}
		loaded++
		totalResources += schema.ResourceCount()
	}
	if loaded == 0 {
		t.Fatal("expected at least one embedded provider schema to load")
	}
	if totalResources == 0 {
		t.Fatal("expected embedded provider schemas to include resource types")
	}
}

func TestLoadProviderSchemaFromFSReturnsNilForMissingFile(t *testing.T) {
	schema, err := LoadProviderSchemaFromFS(fstest.MapFS{}, "missing.json.gz")
	if err != nil {
		t.Fatalf("LoadProviderSchemaFromFS() error = %v", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchemaFromFS() = %#v, want nil", schema)
	}
}

func TestLoadProviderSchemaFromFSReturnsErrorForMalformedInput(t *testing.T) {
	fsys := fstest.MapFS{
		"broken.json":    &fstest.MapFile{Data: []byte("{not-json")},
		"broken.json.gz": &fstest.MapFile{Data: []byte("not-gzip-content")},
	}

	schema, err := LoadProviderSchemaFromFS(fsys, "broken.json")
	if err == nil {
		t.Fatal("LoadProviderSchemaFromFS(broken.json) error = nil, want wrapped JSON error")
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("LoadProviderSchemaFromFS(broken.json) error = %v, want *json.SyntaxError", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchemaFromFS(broken.json) = %#v, want nil", schema)
	}

	schema, err = LoadProviderSchemaFromFS(fsys, "broken.json.gz")
	if err == nil {
		t.Fatal("LoadProviderSchemaFromFS(broken.json.gz) error = nil, want wrapped gzip error")
	}
	if !errors.Is(err, gzip.ErrHeader) {
		t.Fatalf("LoadProviderSchemaFromFS(broken.json.gz) error = %v, want gzip.ErrHeader", err)
	}
	if schema != nil {
		t.Fatalf("LoadProviderSchemaFromFS(broken.json.gz) = %#v, want nil", schema)
	}

	schema, err = LoadProviderSchemaFromFS(nil, "aws.json.gz")
	if err == nil || schema != nil {
		t.Fatalf("LoadProviderSchemaFromFS(nil, ...) = (%#v, %v), want (nil, error)", schema, err)
	}
}

func TestPackageTerraformSchemasScript(t *testing.T) {
	script := filepath.Join("..", "..", "..", "scripts", "test-package_terraform_schemas.sh")
	cmd := exec.Command("bash", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash %s failed: %v\n%s", script, err, string(out))
	}
}

func TestEmbeddedSchemasFSLoadsPackagedProvidersAndInfersIdentityKeys(t *testing.T) {
	t.Parallel()

	fsys := EmbeddedSchemasFS()
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatalf("ReadDir(EmbeddedSchemasFS) error = %v", err)
	}
	loaded := 0
	withIdentity := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".gz" {
			continue
		}
		info, err := LoadProviderSchemaFromFS(fsys, entry.Name())
		if err != nil {
			t.Fatalf("LoadProviderSchemaFromFS(%q) error = %v", entry.Name(), err)
		}
		if info == nil {
			continue
		}
		loaded++
		for _, attrs := range info.ResourceTypes {
			if len(InferIdentityKeys(attrs)) > 0 {
				withIdentity++
			}
		}
	}
	if loaded == 0 || withIdentity == 0 {
		t.Fatalf("loaded=%d withIdentity=%d, want positive packaged provider and identity counts", loaded, withIdentity)
	}
}
