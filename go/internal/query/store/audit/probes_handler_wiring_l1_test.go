// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/capability"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The builders below wire the handlers of the status_fixed capabilities the
// no-store probes drive (probes_handler_l1_nostore_test.go), each as
// serve_router.go builds it: completeCoreStatusRouter, and
// completeCoreReadRouter for the visualization handler. Each has the
// noStoreProbe build signature; a handler with one wiring state ignores
// second. None of these handlers has a store port: they answer from embedded
// or generated artifacts, the request body, the component registry on local
// disk, or the external Prometheus-compatible metrics backend.

// l1ReadAdmissionUnset is why a Reads port stays nil: production
// (serve_router.go) sets at most Profile, and a nil Reads keeps the
// standing static satisfier, so the probe serves the production path.
const l1ReadAdmissionUnset = "production never sets it; nil keeps the standing static satisfier over the embedded artifact, the path production serves"

// l1HandlerPorts is the probedHandlerPorts entry of every handler type the
// no-store probes build; init merges it so this family keeps its entries in
// its own file, and panics on a type probedHandlerPorts already covers rather
// than silently replace that entry.
var l1HandlerPorts = map[reflect.Type]handlerPorts{
	reflect.TypeFor[capability.Handler](): {literal: "capability.Handler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.SurfaceInventoryHandler](): {literal: "SurfaceInventoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}, unset: map[string]string{"Reads": l1ReadAdmissionUnset}},
	reflect.TypeFor[query.QueryPlaybookHandler](): {literal: "QueryPlaybookHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.InvestigationWorkflowHandler](): {literal: "InvestigationWorkflowHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.FactSchemaVersionHandler](): {literal: "FactSchemaVersionHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}, unset: map[string]string{"Reads": l1ReadAdmissionUnset}},
	reflect.TypeFor[query.CollectorExtractionReadinessHandler](): {literal: "CollectorExtractionReadinessHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}, unset: map[string]string{"Reads": l1ReadAdmissionUnset}},
	reflect.TypeFor[query.ComponentExtensionsHandler](): {literal: "ComponentExtensionsHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
	reflect.TypeFor[query.VisualizationHandler](): {
		literal: "VisualizationHandler",
		unset:   map[string]string{"Reads": l1ReadAdmissionUnset},
	},
	reflect.TypeFor[query.MetricsHandler](): {literal: "MetricsHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}},
}

func init() {
	if err := mergeHandlerPorts(probedHandlerPorts, l1HandlerPorts); err != nil {
		panic(err)
	}
}

// mergeHandlerPorts adds every entry of src to dst and fails on a handler
// type dst already covers, so a family's entry never silently replaces
// another's.
func mergeHandlerPorts(dst, src map[reflect.Type]handlerPorts) error {
	for handlerType := range src {
		if _, taken := dst[handlerType]; taken {
			return fmt.Errorf("probedHandlerPorts already covers %s", handlerType)
		}
	}
	for handlerType, spec := range src {
		dst[handlerType] = spec
	}
	return nil
}

func capabilityCatalogBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &capability.Handler{}
}

func surfaceInventoryBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.SurfaceInventoryHandler{}
}

func playbookBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.QueryPlaybookHandler{}
}

func investigationWorkflowBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.InvestigationWorkflowHandler{}
}

func factSchemaVersionBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.FactSchemaVersionHandler{}
}

func extractionReadinessBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.CollectorExtractionReadinessHandler{}
}

func visualizationBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.VisualizationHandler{}
}

// probeComponentID is the component installed in the probe component home.
const probeComponentID = "dev.eshu.collector.audit-probe"

// probeComponentPolicy is the hosted trust policy the probe wires; production
// reads it from the environment (CoreServeDeps.ComponentPolicy).
var probeComponentPolicy = component.Policy{
	Mode:              component.TrustModeAllowlist,
	AllowedIDs:        []string{probeComponentID},
	AllowedPublishers: []string{"eshu-hq"},
	CoreVersion:       "v0.0.5",
}

// componentHomeRoot is the temporary directory componentHome creates, empty
// until a probe first builds the component extensions handler.
// removeComponentHome (called from TestMain) deletes it.
var componentHomeRoot string

// componentHome installs probeComponentID once into a fresh component home
// and returns its path, so the inventory lists a component and its
// diagnostics route answers it. The handler only reads it; TestMain removes
// it after the tests run.
var componentHome = sync.OnceValue(func() string {
	home, err := os.MkdirTemp("", "store-audit-component-home-")
	if err != nil {
		panic(err)
	}
	componentHomeRoot = home
	manifestPath := filepath.Join(home, "manifest.yaml")
	body := strings.NewReplacer("COMPONENT_ID", probeComponentID).Replace(`apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: COMPONENT_ID
  name: audit probe
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.1"
  componentType: collector
  collectorKinds:
    - aws
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: process
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/aws@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  emittedFacts:
    - kind: COMPONENT_ID.observation
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - observed
  consumerContracts:
    reducer:
      phases:
        - source_evidence_only:no_graph_truth
`)
	if err := os.WriteFile(manifestPath, []byte(body), 0o600); err != nil {
		panic(err)
	}
	manifest, err := component.LoadManifest(manifestPath)
	if err != nil {
		panic(err)
	}
	registryHome := filepath.Join(home, "registry")
	if _, err := component.NewRegistry(registryHome).Install(manifestPath, probeComponentPolicy.Verify(manifest)); err != nil {
		panic(err)
	}
	return registryHome
})

// removeComponentHome deletes the component home componentHome created, if
// any. It runs once after every test in the package (TestMain).
func removeComponentHome() error {
	if componentHomeRoot == "" {
		return nil
	}
	return os.RemoveAll(componentHomeRoot)
}

// componentExtensionsBuild wires the component registry readback as
// production does: ComponentHome and Policy from CoreServeDeps.
func componentExtensionsBuild(*audit.Recorder, *audit.GraphRecorder, bool) mounter {
	return &query.ComponentExtensionsHandler{ComponentHome: componentHome(), Policy: probeComponentPolicy}
}

// prometheusRoundTrip answers every query_range request with a canned
// Prometheus matrix: one sample when samples is set, none otherwise.
type prometheusRoundTrip struct{ samples bool }

func (p prometheusRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	values := ""
	if p.samples {
		values = `{"metric":{},"values":[[1700000000,"3"]]}`
	}
	body := fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[%s]}}`, values)
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r,
	}, nil
}

// metricsBuild wires the production Prometheus-compatible source
// (query.NewPrometheusMetricsTimeSeriesSource, as cmd/core-api resolves it)
// over an in-memory transport in both wiring states: the empty history in the
// first, one sample in the second. The source is an external backend, not an
// Eshu store, so the recorders must stay empty either way. The no-source
// branch (a nil Source answers empty points without calling any port) is not
// driven: the port guard requires the production Source port set.
func metricsBuild(_ *audit.Recorder, _ *audit.GraphRecorder, second bool) mounter {
	source, err := query.NewPrometheusMetricsTimeSeriesSource(query.PrometheusMetricsTimeSeriesConfig{
		BaseURL: "http://metrics.invalid", Client: &http.Client{Transport: prometheusRoundTrip{samples: second}},
	})
	if err != nil {
		panic(err)
	}
	return &query.MetricsHandler{Source: source}
}
