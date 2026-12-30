// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/types"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	sdkstatus "github.com/eshu-hq/eshu-sdk/runtimecontract/status"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/tools/go/packages"
	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

const failureCanary = "pq: password authentication failed for user eshu host=db.internal.example"

// failureReader fails every snapshot read with err.
type failureReader struct{ err error }

func (r failureReader) ReadStatusSnapshot(context.Context, time.Time) (RawSnapshot, error) {
	return RawSnapshot{}, r.err
}

func (r failureReader) ReadStatusSnapshotFiltered(
	context.Context, time.Time, SnapshotSelection,
) (RawSnapshot, error) {
	return RawSnapshot{}, r.err
}

// spanRequest returns a GET request whose context carries a recording span, and
// the recorder that captures it.
func spanRequest(t *testing.T, target string) (*http.Request, *tracetest.SpanRecorder, trace.Span, context.CancelFunc) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	ctx, cancel := context.WithCancel(ctx)
	return httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx), recorder, span, cancel
}

func captureLogs(t *testing.T) *logging.Buffer {
	t.Helper()
	buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})
	return buf
}

// TestServeHTTPLoadFailureHidesBackendText proves a failing reader answers the
// fixed load message, never the backend text, records the fault on the request
// span, and logs it server-side.
func TestServeHTTPLoadFailureHidesBackendText(t *testing.T) {
	logs := captureLogs(t)
	handler, err := NewHTTPHandler(failureReader{err: errors.New(failureCanary)}, HTTPHandlerOptions{})
	if err != nil {
		t.Fatalf("NewHTTPHandler() error = %v", err)
	}
	req, recorder, span, cancel := spanRequest(t, "/admin/status")
	defer cancel()
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	span.End()

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "password") || strings.Contains(rec.Body.String(), "db.internal") {
		t.Fatalf("body leaks backend text: %q", rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != LoadFailureMessage {
		t.Fatalf("body = %q, want %q", got, LoadFailureMessage)
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Status().Code != codes.Error {
		t.Fatalf("span status not Error: %+v", ended)
	}
	var sawException bool
	for _, ev := range ended[0].Events() {
		sawException = sawException || ev.Name == "exception"
	}
	if !sawException {
		t.Fatalf("span lost the exception event: %+v", ended[0].Events())
	}
	if !strings.Contains(logs.String(), "password authentication failed") {
		t.Fatalf("server-side log lost the error: %q", logs.String())
	}
}

// TestWriteReadFailureRenderMessageHidesBackendText proves the render-failure
// answer is the fixed render message and never the renderer's error text. The
// SDK handler's render-error branch at runtimecontract/status/http.go:67-70 is
// exactly this WriteReadFailure call with RenderFailureMessage.
//
// At runtimecontract v0.1.0-rc.1 that branch cannot be reached through the
// exported API: RawSnapshot and Report hold no float64; every RenderJSON
// payload float derives from time.Duration.Seconds(); every timestamp is
// rendered as an RFC3339 string; and the status tree has no custom JSON or
// text marshaler. A pathological-fill probe of RawSnapshot (year-10000 times,
// MaxInt64 durations, and NaN-capable values where representable) still
// returned err=nil from RenderJSON. The delegate pin is therefore the strongest
// core-side proof, not equivalent end-to-end ServeHTTP coverage. If a future
// SDK adds a data-sourced float64, raw time.Time, any, json.RawMessage, or a
// custom marshaler to the statusReportJSON tree, this pin is no longer
// sufficient; the package-internal end-to-end render-seam test is tracked in
// eshu-hq/eshu-sdk#152.
func TestWriteReadFailureRenderMessageHidesBackendText(t *testing.T) {
	captureLogs(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/status", nil)

	WriteReadFailure(rec, req, errors.New(failureCanary), RenderFailureMessage)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("body leaks renderer text: %q", rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != RenderFailureMessage {
		t.Fatalf("body = %q, want %q", got, RenderFailureMessage)
	}
}

// TestServeHTTPClientCancelIsNotAServerFault proves a canceled request answers
// 499 with the fixed body, adds the client-cancel event, and leaves the span
// status and the server log untouched.
func TestServeHTTPClientCancelIsNotAServerFault(t *testing.T) {
	logs := captureLogs(t)
	err := fmt.Errorf("%s: %w", failureCanary, context.Canceled)
	handler, herr := NewHTTPHandler(failureReader{err: err}, HTTPHandlerOptions{})
	if herr != nil {
		t.Fatalf("NewHTTPHandler() error = %v", herr)
	}
	req, recorder, span, cancel := spanRequest(t, "/admin/status")
	cancel()
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)
	span.End()

	if rec.Code != StatusClientClosedRequest {
		t.Fatalf("status = %d, want %d", rec.Code, StatusClientClosedRequest)
	}
	if strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("body leaks backend text: %q", rec.Body.String())
	}
	ended := recorder.Ended()
	if len(ended) != 1 || ended[0].Status().Code == codes.Error {
		t.Fatalf("client cancel marked span as error: %+v", ended)
	}
	var sawCancel bool
	for _, ev := range ended[0].Events() {
		if ev.Name == "exception" {
			t.Fatal("client cancel recorded an exception event")
		}
		sawCancel = sawCancel || ev.Name == ClientCanceledEvent
	}
	if !sawCancel {
		t.Fatal("client cancel event missing")
	}
	if logs.Len() != 0 {
		t.Fatalf("client cancel logged as a fault: %q", logs.String())
	}
}

// TestWriteReadFailureCanceledErrorOnLiveRequestIsAFault proves a
// context.Canceled from an inner context on a live request stays a 500.
func TestWriteReadFailureCanceledErrorOnLiveRequestIsAFault(t *testing.T) {
	captureLogs(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)

	WriteReadFailure(rec, req, fmt.Errorf("inner: %w", context.Canceled), "boom failed")

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// TestServeHTTPDeadlineExceededIsAServerFault proves a status read that hit its
// deadline answers 500 with the fixed body and a server-side log, not the 499
// reserved for a caller cancel.
func TestServeHTTPDeadlineExceededIsAServerFault(t *testing.T) {
	logs := captureLogs(t)
	err := fmt.Errorf("%s: %w", failureCanary, context.DeadlineExceeded)
	handler, herr := NewHTTPHandler(failureReader{err: err}, HTTPHandlerOptions{})
	if herr != nil {
		t.Fatalf("NewHTTPHandler() error = %v", herr)
	}
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/status", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != LoadFailureMessage {
		t.Fatalf("body = %q, want %q", got, LoadFailureMessage)
	}
	if !strings.Contains(logs.String(), "password authentication failed") {
		t.Fatalf("deadline fault was not logged: %q", logs.String())
	}
}

// statusReportNonNullGuarantees records every StatusReport field whose Go type
// could encode null (a slice, map, or pointer without omitempty) but which the
// builders behind RenderJSON(BuildReport(...)) never leave nil, so the schema
// documents it as non-nullable. Each entry names the guarantee. A field that
// loses its guarantee must become nullable in runtime-admin-v1.yaml instead.
var statusReportNonNullGuarantees = map[string]string{
	"flow":                                 "buildFlowSummaries always returns the collector, projector, and reducer lanes",
	"health.reasons":                       "evaluateHealth sets at least one reason on every branch",
	"scopes":                               "cloneCounts returns an empty map for no counts",
	"generations":                          "cloneCounts returns an empty map for no counts",
	"stages":                               "summarizeStages returns a non-nil slice and slices.Clone keeps it non-nil",
	"domains":                              "domainBacklogsJSON allocates with make",
	"queue_blockages":                      "queueBlockagesJSON allocates with make",
	"coordinator.collector_instances":      "coordinatorJSON allocates with make",
	"coordinator.run_status_counts":        "shared.NamedCountsJSON allocates with make",
	"coordinator.work_item_status_counts":  "shared.NamedCountsJSON allocates with make",
	"coordinator.completeness_counts":      "shared.NamedCountsJSON allocates with make",
	"collector_runtimes.evidence_sources":  "collector uniqueNonEmptyStrings allocates with make",
	"aws_freshness.status_counts":          "cloud.AWSFreshnessJSONFrom allocates with make",
	"semantic_extraction.supported_states": "semantic.ExtractionSupportedStates clones a non-empty vocabulary",
	"semantic_extraction.supported_provider_profile_states": "semantic.ProviderProfileSupportedStates clones a non-empty vocabulary",
	"answer_narration.supported_states":                     "AnswerNarrationSupportedStates clones a non-empty vocabulary",
	"answer_narration.supported_reasons":                    "AnswerNarrationSupportedReasons clones a non-empty vocabulary",
	"answer_narration.validator_reason_codes":               "AnswerNarrationValidatorReasonCodes clones a non-empty vocabulary",
	"repository_selection.states":                           "repositorySelectionJSONFrom uses cloneCounts",
	"repository_selection.classifications":                  "repositorySelectionJSONFrom uses cloneCounts",
	"terraform_state.last_serials":                          "tfstate.ReportJSONFrom allocates with make",
	"terraform_state.recent_warnings":                       "tfstate.ReportJSONFrom allocates with make",
	"terraform_state.warnings_by_kind":                      "tfstate.ReportJSONFrom allocates a map literal",
	"terraform_state.warning_summary":                       "tfstate.ReportJSONFrom allocates with make",
}

// runtimeAdminRoutes is every route the shared runtime admin mux can mount,
// with the methods its handler serves.
var runtimeAdminRoutes = map[string][]string{
	"/healthz":                            {"get", "head"},
	"/readyz":                             {"get", "head"},
	"/metrics":                            {"get", "head"},
	"/admin/status":                       {"get", "head"},
	"/admin/replay":                       {"post"},
	"/admin/refinalize":                   {"post"},
	"/admin/replay-collector-generations": {"post"},
	"/admin/retire-legacy-workloads":      {"post"},
}

// runtimeAdminRouteSources are the files that register runtime admin routes.
var runtimeAdminRouteSources = []string{
	"../runtime/admin.go",
	"../runtime/recovery_handler.go",
	"../runtime/legacy_workload_retirement_handler.go",
}

var muxRoutePattern = regexp.MustCompile(`mux\.Handle(?:Func)?\(\s*"([^"]+)"`)

func reportContractErrors(t *testing.T, errs []string) {
	t.Helper()
	sort.Strings(errs)
	for _, err := range errs {
		t.Error(err)
	}
}

// TestRuntimeAdminOpenAPIStatusReportMatchesGoWireType pins StatusReport to the
// Go type RenderJSON marshals: same keys, required exactly when the Go field is
// not omitempty, matching scalar types, and nullability that agrees with Go.
func TestRuntimeAdminOpenAPIStatusReportMatchesGoWireType(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	checker := newGoWireChecker(doc, statusReportNonNullGuarantees)
	checker.compare(sdkStatusReportType(t), doc.component(t, "StatusReport"), "")
	for path := range statusReportNonNullGuarantees {
		if !checker.used[path] {
			checker.errs = append(checker.errs, path+": stale non-null guarantee; the field is omitempty, nullable, or gone")
		}
	}
	reportContractErrors(t, checker.errs)
}

// TestRuntimeAdminOpenAPIRenderJSONConformsToStatusReport validates rendered
// reports against StatusReport: the empty report (only always-present keys)
// and the max fixture (every optional section populated).
func TestRuntimeAdminOpenAPIRenderJSONConformsToStatusReport(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	statusReport := doc.component(t, "StatusReport")
	fixtures := map[string]RawSnapshot{
		"empty": {},
		"max":   maxRawSnapshot(),
	}
	for name, raw := range fixtures {
		rendered, err := RenderJSON(BuildReport(raw, DefaultOptions()))
		if err != nil {
			t.Fatalf("%s: RenderJSON() error = %v", name, err)
		}
		var decoded any
		if err := json.Unmarshal(rendered, &decoded); err != nil {
			t.Fatalf("%s: RenderJSON() output is not JSON: %v", name, err)
		}
		var errs []string
		doc.validateInstance(statusReport, decoded, "", &errs)
		for index := range errs {
			errs[index] = name + " report: " + errs[index]
		}
		reportContractErrors(t, errs)
	}
}

// TestRuntimeAdminOpenAPIDocumentsEveryGoldenKeyPath resolves every key path
// locked by the RenderJSON key-path golden through the StatusReport schema.
func TestRuntimeAdminOpenAPIDocumentsEveryGoldenKeyPath(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	raw, err := os.ReadFile(renderJSONKeyPathsGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", renderJSONKeyPathsGoldenPath, err)
	}
	statusReport := doc.component(t, "StatusReport")
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if err := doc.lookupDottedPath(statusReport, line); err != nil {
			t.Errorf("golden key path %s: %v", line, err)
		}
	}
}

// TestRuntimeAdminOpenAPIHasNoBareOrOpenObjects rejects object schemas that
// say nothing about their members, and property-bearing objects that leave
// additionalProperties unstated.
func TestRuntimeAdminOpenAPIHasNoBareOrOpenObjects(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	var errs []string
	walkSchemaNodes(doc.root, "#", func(pointer string, node map[string]any) {
		if !hasType(node, "object") {
			return
		}
		_, hasProps := node["properties"]
		_, hasExtra := node["additionalProperties"]
		described := hasProps || hasExtra
		for _, keyword := range []string{"$ref", "allOf", "oneOf", "anyOf", "patternProperties"} {
			if _, ok := node[keyword]; ok {
				described = true
			}
		}
		if !described {
			errs = append(errs, pointer+": bare object schema (no properties, additionalProperties, or combinator)")
		}
		if hasProps && !hasExtra {
			errs = append(errs, pointer+": object with properties must state additionalProperties")
		}
	})
	reportContractErrors(t, errs)
}

// TestRuntimeAdminOpenAPIDescribesEveryProperty requires a description on
// every property of every schema, inline or component.
func TestRuntimeAdminOpenAPIDescribesEveryProperty(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	var errs []string
	walkSchemaNodes(doc.root, "#", func(pointer string, node map[string]any) {
		props, ok := node["properties"].(map[string]any)
		if !ok {
			return
		}
		for name, prop := range props {
			propNode, _ := prop.(map[string]any)
			description, _ := propNode["description"].(string)
			if strings.TrimSpace(description) == "" {
				errs = append(errs, pointer+"/properties/"+name+": property has no description")
			}
		}
	})
	reportContractErrors(t, errs)
}

// TestRuntimeAdminOpenAPIDocumentsEveryMountedRoute ties the paths object to
// the routes the runtime admin mux registers, in both directions, and checks
// the probe failure answer on both probes.
func TestRuntimeAdminOpenAPIDocumentsEveryMountedRoute(t *testing.T) {
	t.Parallel()

	mounted := map[string]bool{}
	for _, source := range runtimeAdminRouteSources {
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatalf("read %s: %v", source, err)
		}
		for _, match := range muxRoutePattern.FindAllStringSubmatch(string(raw), -1) {
			mounted[match[1]] = true
		}
	}
	for route := range runtimeAdminRoutes {
		if !mounted[route] {
			t.Errorf("%s: expected route is not registered in %v", route, runtimeAdminRouteSources)
		}
	}
	for route := range mounted {
		if _, ok := runtimeAdminRoutes[route]; !ok {
			t.Errorf("%s: registered route is missing from runtimeAdminRoutes", route)
		}
	}

	doc := loadRuntimeAdminOpenAPI(t)
	paths, _ := doc.root["paths"].(map[string]any)
	for route, methods := range runtimeAdminRoutes {
		item, ok := paths[route].(map[string]any)
		if !ok {
			t.Errorf("%s: mounted route is not documented under paths", route)
			continue
		}
		for _, method := range methods {
			if _, ok := item[method].(map[string]any); !ok {
				t.Errorf("%s: method %s is not documented", route, method)
			}
		}
	}
	for route := range paths {
		if _, ok := runtimeAdminRoutes[route]; !ok {
			t.Errorf("%s: documented path is not mounted by the runtime admin mux", route)
		}
	}
	for _, probe := range []string{"/healthz", "/readyz"} {
		item, _ := paths[probe].(map[string]any)
		for _, method := range []string{"get", "head"} {
			operation, _ := item[method].(map[string]any)
			responses, _ := operation["responses"].(map[string]any)
			if _, ok := responses["503"]; !ok {
				t.Errorf("%s %s: the shared probe handler answers 503 on a failed check, but 503 is not documented", method, probe)
			}
		}
	}
}

// runtimeAdminOpenAPIPath is the checked-in runtime admin contract, relative
// to this package directory.
const runtimeAdminOpenAPIPath = "../../../docs/openapi/runtime-admin-v1.yaml"

// openAPIDoc is the decoded runtime admin contract plus its component schemas.
type openAPIDoc struct {
	root    map[string]any
	schemas map[string]any
}

// loadRuntimeAdminOpenAPI decodes docs/openapi/runtime-admin-v1.yaml.
func loadRuntimeAdminOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	raw, err := os.ReadFile(runtimeAdminOpenAPIPath)
	if err != nil {
		t.Fatalf("read %s: %v", runtimeAdminOpenAPIPath, err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(raw, &root); err != nil {
		t.Fatalf("decode %s: %v", runtimeAdminOpenAPIPath, err)
	}
	components, _ := root["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if len(schemas) == 0 {
		t.Fatalf("%s has no components.schemas", runtimeAdminOpenAPIPath)
	}
	return openAPIDoc{root: root, schemas: schemas}
}

// component returns one named component schema or fails the test.
func (d openAPIDoc) component(t *testing.T, name string) map[string]any {
	t.Helper()
	schema, ok := d.schemas[name].(map[string]any)
	if !ok {
		t.Fatalf("components.schemas.%s is missing", name)
	}
	return schema
}

// resolve follows a local #/components/schemas/ $ref chain. Sibling keywords
// next to a $ref (such as description) do not change the structure.
func (d openAPIDoc) resolve(node map[string]any) (map[string]any, error) {
	for range 16 {
		ref, ok := node["$ref"].(string)
		if !ok {
			return node, nil
		}
		name, found := strings.CutPrefix(ref, "#/components/schemas/")
		if !found {
			return nil, fmt.Errorf("unsupported $ref %q", ref)
		}
		next, ok := d.schemas[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unresolved $ref %q", ref)
		}
		node = next
	}
	return nil, fmt.Errorf("$ref chain too deep")
}

// schemaTypes returns the JSON Schema type keyword as a list; OpenAPI 3.1
// allows either one string or an array such as ["array", "null"].
func schemaTypes(node map[string]any) []string {
	switch value := node["type"].(type) {
	case string:
		return []string{value}
	case []any:
		out := make([]string, 0, len(value))
		for _, entry := range value {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

func hasType(node map[string]any, want string) bool {
	return slices.Contains(schemaTypes(node), want)
}

func schemaProperties(node map[string]any) map[string]any {
	props, _ := node["properties"].(map[string]any)
	return props
}

func requiredNames(node map[string]any) map[string]bool {
	out := map[string]bool{}
	list, _ := node["required"].([]any)
	for _, entry := range list {
		if name, ok := entry.(string); ok {
			out[name] = true
		}
	}
	return out
}

func joinJSONPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// validateInstance checks one decoded JSON value against a schema node: every
// emitted key is documented, every required key is present, null appears only
// where the schema allows it, and scalar types, enums, and date-times agree.
func (d openAPIDoc) validateInstance(node map[string]any, value any, path string, errs *[]string) {
	fail := func(format string, args ...any) {
		*errs = append(*errs, fmt.Sprintf("%s: %s", path, fmt.Sprintf(format, args...)))
	}
	schema, err := d.resolve(node)
	if err != nil {
		fail("%v", err)
		return
	}
	switch typed := value.(type) {
	case nil:
		if !hasType(schema, "null") {
			fail("rendered null but the schema does not allow null")
		}
	case map[string]any:
		if !hasType(schema, "object") {
			fail("rendered an object but the schema type is %v", schemaTypes(schema))
			return
		}
		for name := range requiredNames(schema) {
			if _, ok := typed[name]; !ok {
				fail("required property %q is absent from the rendered object", name)
			}
		}
		props := schemaProperties(schema)
		for key, child := range typed {
			childPath := joinJSONPath(path, key)
			if prop, ok := props[key].(map[string]any); ok {
				d.validateInstance(prop, child, childPath, errs)
				continue
			}
			if extra, ok := schema["additionalProperties"].(map[string]any); ok {
				d.validateInstance(extra, child, childPath, errs)
				continue
			}
			*errs = append(*errs, fmt.Sprintf("%s: rendered key is not documented in the schema", childPath))
		}
	case []any:
		if !hasType(schema, "array") {
			fail("rendered an array but the schema type is %v", schemaTypes(schema))
			return
		}
		items, ok := schema["items"].(map[string]any)
		if !ok {
			fail("array schema has no items")
			return
		}
		for _, entry := range typed {
			d.validateInstance(items, entry, path, errs)
		}
	case string:
		if !hasType(schema, "string") {
			fail("rendered a string but the schema type is %v", schemaTypes(schema))
			return
		}
		if enum, ok := schema["enum"].([]any); ok && !slices.Contains(enum, any(typed)) {
			fail("value %q is not in the documented enum %v", typed, enum)
		}
		if schema["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, typed); err != nil {
				fail("value %q is not an RFC 3339 date-time", typed)
			}
		}
	case float64:
		switch {
		case hasType(schema, "integer") && typed == math.Trunc(typed):
		case hasType(schema, "number"):
		default:
			fail("rendered number %v but the schema type is %v", typed, schemaTypes(schema))
		}
	case bool:
		if !hasType(schema, "boolean") {
			fail("rendered a boolean but the schema type is %v", schemaTypes(schema))
		}
	default:
		fail("unexpected decoded JSON type %T", value)
	}
}

// lookupDottedPath resolves one dotted key path (arrays transparent, map keys
// matched through additionalProperties) from the given schema.
func (d openAPIDoc) lookupDottedPath(root map[string]any, dotted string) error {
	node := root
	for _, segment := range strings.Split(dotted, ".") {
		schema, err := d.resolve(node)
		if err != nil {
			return err
		}
		for hasType(schema, "array") {
			items, ok := schema["items"].(map[string]any)
			if !ok {
				return fmt.Errorf("array schema without items before %q", segment)
			}
			if schema, err = d.resolve(items); err != nil {
				return err
			}
		}
		if prop, ok := schemaProperties(schema)[segment].(map[string]any); ok {
			node = prop
			continue
		}
		if extra, ok := schema["additionalProperties"].(map[string]any); ok {
			node = extra
			continue
		}
		return fmt.Errorf("segment %q is not documented", segment)
	}
	return nil
}

// walkSchemaNodes visits every mapping in the document with its JSON pointer.
// It skips example payloads, which are data rather than schema.
func walkSchemaNodes(node any, pointer string, visit func(pointer string, node map[string]any)) {
	switch typed := node.(type) {
	case map[string]any:
		visit(pointer, typed)
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if key == "example" || key == "examples" {
				continue
			}
			escaped := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			walkSchemaNodes(typed[key], pointer+"/"+escaped, visit)
		}
	case []any:
		for index, entry := range typed {
			walkSchemaNodes(entry, pointer+"/"+strconv.Itoa(index), visit)
		}
	}
}

// goWireChecker compares a Go JSON wire type against a schema: every json
// field is a documented property and every property is a json field, required
// matches the absence of omitempty, scalar types agree, and a field that can
// encode null (a nil slice, map, or pointer without omitempty) is either
// nullable in the schema or recorded in nonNull with the builder that
// guarantees it is never nil. It inspects the wire type through go/types
// because statusReportJSON now lives in the pinned SDK package
// (eshu-sdk#143 AC3); every check below is the 1:1 translation of the former
// reflect-based comparison against the same unexported type.
type goWireChecker struct {
	doc     openAPIDoc
	nonNull map[string]string
	used    map[string]bool
	errs    []string
}

func newGoWireChecker(doc openAPIDoc, nonNull map[string]string) *goWireChecker {
	return &goWireChecker{doc: doc, nonNull: nonNull, used: map[string]bool{}}
}

func (c *goWireChecker) fail(path, format string, args ...any) {
	c.errs = append(c.errs, fmt.Sprintf("%s: %s", path, fmt.Sprintf(format, args...)))
}

// sdkStatusReportType loads statusReportJSON from the pinned SDK status
// package (hermetic from the module cache) as a go/types.Type.
func sdkStatusReportType(t *testing.T) types.Type {
	t.Helper()
	loaded, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedDeps | packages.NeedImports,
		Dir:  ".",
		Env:  append(os.Environ(), "GOWORK=off"),
	}, "github.com/eshu-hq/eshu-sdk/runtimecontract/status")
	if err != nil {
		t.Fatalf("load SDK status package: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Errors) > 0 {
		t.Fatalf("load SDK status package: got %d packages, errors %v", len(loaded), loaded)
	}
	obj := loaded[0].Types.Scope().Lookup("statusReportJSON")
	if obj == nil {
		t.Fatal("pinned SDK status package has no statusReportJSON type")
	}
	return obj.Type()
}

func derefTypes(goType types.Type) types.Type {
	for {
		goType = types.Unalias(goType)
		if ptr, ok := goType.(*types.Pointer); ok {
			goType = ptr.Elem()
			continue
		}
		return goType
	}
}

func isTimeType(goType types.Type) bool {
	named, ok := types.Unalias(goType).(*types.Named)
	return ok && named.Obj() != nil && named.Obj().Pkg() != nil &&
		named.Obj().Pkg().Path() == "time" && named.Obj().Name() == "Time"
}

func isNilableType(goType types.Type) bool {
	switch goType.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map:
		return true
	}
	return false
}

func (c *goWireChecker) compare(goType types.Type, node map[string]any, path string) {
	schema, err := c.doc.resolve(node)
	if err != nil {
		c.fail(path, "%v", err)
		return
	}
	goType = derefTypes(goType)
	expect := func(want string) {
		if !hasType(schema, want) {
			c.fail(path, "Go type %s encodes %s but the schema type is %v", goType, want, schemaTypes(schema))
		}
	}
	if isTimeType(goType) {
		expect("string")
		return
	}
	switch underlying := goType.Underlying().(type) {
	case *types.Struct:
		c.compareStruct(goType, underlying, schema, path)
	case *types.Slice:
		expect("array")
		items, ok := schema["items"].(map[string]any)
		if !ok {
			c.fail(path, "array schema has no items")
			return
		}
		c.compare(underlying.Elem(), items, path)
	case *types.Array:
		expect("array")
		items, ok := schema["items"].(map[string]any)
		if !ok {
			c.fail(path, "array schema has no items")
			return
		}
		c.compare(underlying.Elem(), items, path)
	case *types.Map:
		expect("object")
		extra, ok := schema["additionalProperties"].(map[string]any)
		if !ok {
			c.fail(path, "Go map %s needs an additionalProperties schema", goType)
			return
		}
		c.compare(underlying.Elem(), extra, path)
	case *types.Basic:
		switch underlying.Kind() {
		case types.String, types.UntypedString:
			expect("string")
		case types.Bool, types.UntypedBool:
			expect("boolean")
		case types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Uintptr,
			types.UntypedInt:
			expect("integer")
		case types.Float32, types.Float64, types.UntypedFloat:
			expect("number")
		default:
			c.fail(path, "unsupported Go kind %v", underlying.Kind())
		}
	default:
		c.fail(path, "unsupported Go type %s", goType)
	}
}

func (c *goWireChecker) compareStruct(goType types.Type, structType *types.Struct, schema map[string]any, path string) {
	if !hasType(schema, "object") {
		c.fail(path, "Go struct %s but the schema type is %v", goType, schemaTypes(schema))
		return
	}
	props := schemaProperties(schema)
	required := requiredNames(schema)
	seen := map[string]bool{}
	for _, field := range goJSONFields(structType) {
		seen[field.name] = true
		fieldPath := joinJSONPath(path, field.name)
		propNode, ok := props[field.name].(map[string]any)
		if !ok {
			c.fail(fieldPath, "Go %s emits this key but the schema has no such property", goType)
			continue
		}
		switch {
		case field.omitempty && required[field.name]:
			c.fail(fieldPath, "listed in required but the Go field is omitempty")
		case !field.omitempty && !required[field.name]:
			c.fail(fieldPath, "always emitted (no omitempty) but missing from required")
		}
		nilable := isNilableType(field.typ)
		nullable := hasType(propNode, "null")
		switch {
		case nullable && field.omitempty:
			c.fail(fieldPath, "nullable in the schema but omitempty in Go, so null is never emitted")
		case nullable && !nilable:
			c.fail(fieldPath, "nullable in the schema but Go type %s cannot encode null", field.typ)
		case !nullable && nilable && !field.omitempty:
			if _, ok := c.nonNull[fieldPath]; ok {
				c.used[fieldPath] = true
			} else {
				c.fail(fieldPath, "a nil Go %s without omitempty encodes null, but the schema does not allow null", field.typ)
			}
		}
		c.compare(field.typ, propNode, fieldPath)
	}
	for name := range props {
		if !seen[name] {
			c.fail(joinJSONPath(path, name), "schema property has no json field on Go %s", goType)
		}
	}
	for name := range required {
		if _, ok := props[name]; !ok {
			c.fail(joinJSONPath(path, name), "listed in required but not declared in properties")
		}
	}
}

// goJSONField is one encoding/json-visible struct field.
type goJSONField struct {
	name      string
	omitempty bool
	typ       types.Type
}

// goJSONFields lists the fields encoding/json emits for a struct type,
// flattening untagged embedded structs the way encoding/json does.
func goJSONFields(structType *types.Struct) []goJSONField {
	var out []goJSONField
	for index := range structType.NumFields() {
		field := structType.Field(index)
		tag := reflect.StructTag(structType.Tag(index)).Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		if field.Embedded() && name == "" {
			if _, isPtr := types.Unalias(field.Type()).(*types.Pointer); !isPtr {
				if embedded, ok := field.Type().Underlying().(*types.Struct); ok {
					out = append(out, goJSONFields(embedded)...)
					continue
				}
			}
		}
		if !field.Exported() {
			continue
		}
		if name == "" {
			name = field.Name()
		}
		optionList := strings.Split(options, ",")
		out = append(out, goJSONField{
			name:      name,
			omitempty: slices.Contains(optionList, "omitempty") || slices.Contains(optionList, "omitzero"),
			typ:       field.Type(),
		})
	}
	return out
}

// frozenStatusReadAdmission pins the exact method set behind the
// versioned #9669 D6 admission contract for the Status family reads
// the status endpoints admit through Reader. A renamed, added,
// removed, or re-signed method fails here until that list is
// deliberately updated; bump StatusReadAdmissionContractVersion
// alongside (manually — the bump is convention, the frozen list is the
// enforcement) so dest consumers can pin the shape, keeping the
// eshu-api extraction boundary from drifting silently.
//
// D-wave consumer: D6 (Status + SupplyChain reads, per the arbiter
// D-wave ruling on #9669).
var frozenStatusReadAdmission = []string{
	"ReadStatusSnapshot func(context.Context, time.Time) (status.RawSnapshot, error)",
	"ReadStatusSnapshotFiltered func(context.Context, time.Time, status.SnapshotSelection) (status.RawSnapshot, error)",
}

// statusReadAdmissionWitness proves StatusReadAdmission is satisfiable
// with the minimal shape: the two snapshot reads, no wider store
// surface.
type statusReadAdmissionWitness struct{}

func (statusReadAdmissionWitness) ReadStatusSnapshot(context.Context, time.Time) (RawSnapshot, error) {
	return RawSnapshot{}, nil
}

func (statusReadAdmissionWitness) ReadStatusSnapshotFiltered(context.Context, time.Time, SnapshotSelection) (RawSnapshot, error) {
	return RawSnapshot{}, nil
}

var _ StatusReadAdmission = statusReadAdmissionWitness{}

// statusReadAdmissionMethodSet reflects the live StatusReadAdmission
// method set into sorted "name signature" strings for comparison with
// the frozen list.
func statusReadAdmissionMethodSet(t *testing.T, iface any) []string {
	t.Helper()
	rt := reflect.TypeOf(iface).Elem()
	var got []string
	for i := 0; i < rt.NumMethod(); i++ {
		m := rt.Method(i)
		got = append(got, m.Name+" "+m.Type.String())
	}
	sort.Strings(got)
	return got
}

// TestStatusReadAdmissionContractIsVersioned pins the #9669 D6
// admission-contract version for the Status family reads (the status
// endpoints admit through Reader). The version value plus the frozen
// method set below are the enforcement: a breaking change to the
// admission shape fails this test until the version bumps in the same
// diff.
func TestStatusReadAdmissionContractIsVersioned(t *testing.T) {
	t.Parallel()

	if StatusReadAdmissionContractVersion != "v0" {
		t.Errorf("StatusReadAdmissionContractVersion = %q, want %q: bump it deliberately with the shape change", StatusReadAdmissionContractVersion, "v0")
	}
	got := statusReadAdmissionMethodSet(t, (*StatusReadAdmission)(nil))
	if len(got) != len(frozenStatusReadAdmission) {
		t.Fatalf("StatusReadAdmission method set = %q (len %d), want frozen %q (len %d): bump %s with the shape change", got, len(got), frozenStatusReadAdmission, len(frozenStatusReadAdmission), StatusReadAdmissionContractVersion)
	}
	for i := range got {
		if got[i] != frozenStatusReadAdmission[i] {
			t.Errorf("StatusReadAdmission method set differs at index %d: got %q, want %q: bump %s with the shape change", i, got[i], frozenStatusReadAdmission[i], StatusReadAdmissionContractVersion)
		}
	}
}

// TestStatusReadAdmissionWireShapesAreSealed proves the seal on the pin:
// exactly the two aliased snapshot reads, with no List, Append, Exec,
// or snapshot-write surface riding along. The frozen method-set
// contract test pins the exact names; this test pins the exclusion the
// arbiter ruling demands.
func TestStatusReadAdmissionWireShapesAreSealed(t *testing.T) {
	t.Parallel()

	rt := reflect.TypeOf((*StatusReadAdmission)(nil)).Elem()
	if rt.NumMethod() != 2 {
		t.Fatalf("StatusReadAdmission has %d methods, want exactly 2: the seal forbids any wider surface", rt.NumMethod())
	}
	for i := 0; i < rt.NumMethod(); i++ {
		name := rt.Method(i).Name
		for _, banned := range []string{"List", "Append", "Exec", "Write", "Ledger"} {
			if strings.Contains(name, banned) {
				t.Errorf("StatusReadAdmission.%s contains %q: list, append, exec, and ledger legs stay out of this pin", name, banned)
			}
		}
	}
}

// seededStatusReadAdmissionDrift is a deliberately widened copy of the
// pin: the two frozen reads plus a ledger Exec no Status leg admits
// through. It never ships; it proves the frozen-set comparison below
// can see a one-method widening.
type seededStatusReadAdmissionDrift interface {
	StatusReadAdmission
	Exec(context.Context, string, ...any) error
}

// TestStatusReadAdmissionSeededDriftIsDetected is the RED half of the
// seeded-drift pair: the same reflect comparison the contract test runs
// must report a mismatch on the planted widening. It passes on a clean
// tree precisely because the guard fires on drift — a guard that cannot
// see the seeded method is no guard.
func TestStatusReadAdmissionSeededDriftIsDetected(t *testing.T) {
	t.Parallel()

	got := statusReadAdmissionMethodSet(t, (*seededStatusReadAdmissionDrift)(nil))
	if reflect.DeepEqual(got, frozenStatusReadAdmission) {
		t.Fatal("seeded widening (Exec) matches the frozen set: the comparison cannot see drift")
	}
	if len(got) != len(frozenStatusReadAdmission)+1 {
		t.Fatalf("seeded drift method set len = %d, want frozen len + 1 (%d): the seed is malformed", len(got), len(frozenStatusReadAdmission)+1)
	}
	for _, want := range frozenStatusReadAdmission {
		found := false
		for _, have := range got {
			if have == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("seeded drift dropped frozen entry %q: the seed must only widen, never narrow", want)
		}
	}
}

// TestOperationsComposesSnapshotSectionsAndLiveActivity verifies the
// operations-board read model carries health, collector heartbeat, stage
// summaries, domain backlogs, and queue depth straight from an already-loaded
// Report, and joins in the separately-fetched live-activity rows with their
// truncation/limit metadata.
func TestOperationsComposesSnapshotSectionsAndLiveActivity(t *testing.T) {
	asOf := time.Date(2026, 7, 12, 3, 0, 0, 0, time.UTC)
	report := Report{
		AsOf:   asOf,
		Health: HealthSummary{State: "degraded", Reasons: []string{"queue_backlog"}},
		Queue: QueueSnapshot{
			Total:       40,
			Outstanding: 12,
			InFlight:    4,
		},
		StageSummaries: []StageSummary{
			{Stage: "reducer", Pending: 3, Claimed: 2},
		},
		DomainBacklogs: []DomainBacklog{
			{Domain: "workload_materialization", Outstanding: 5, OldestAge: 6 * time.Minute},
		},
		Coordinator: &CoordinatorSnapshot{
			CollectorInstances: []collector.InstanceSummary{
				{
					InstanceID:     "github-1",
					CollectorKind:  "github",
					Enabled:        true,
					ClaimsEnabled:  true,
					LastObservedAt: asOf.Add(-30 * time.Second),
				},
			},
		},
	}
	activity := []LiveActivityRow{
		{WorkItemID: "wi-1", Stage: "reducer", Status: "claimed", UpdatedAt: asOf.Add(-5 * time.Second)},
	}

	got := Operations(report, activity, true, 100)

	if got.AsOf != asOf {
		t.Fatalf("AsOf = %v, want %v", got.AsOf, asOf)
	}
	if got.Health.State != "degraded" {
		t.Fatalf("Health.State = %q, want degraded", got.Health.State)
	}
	if len(got.Collectors) != 1 || got.Collectors[0].InstanceID != "github-1" {
		t.Fatalf("Collectors not projected: %+v", got.Collectors)
	}
	if got.Collectors[0].LastObservedAt != asOf.Add(-30*time.Second) {
		t.Fatalf("Collectors[0].LastObservedAt = %v, want heartbeat carried through", got.Collectors[0].LastObservedAt)
	}
	if len(got.StageSummaries) != 1 || got.StageSummaries[0].Stage != "reducer" {
		t.Fatalf("StageSummaries not projected: %+v", got.StageSummaries)
	}
	if len(got.DomainBacklogs) != 1 || got.DomainBacklogs[0].Domain != "workload_materialization" {
		t.Fatalf("DomainBacklogs not projected: %+v", got.DomainBacklogs)
	}
	if got.Queue.Outstanding != 12 {
		t.Fatalf("Queue.Outstanding = %d, want 12", got.Queue.Outstanding)
	}
	if len(got.LiveActivity) != 1 || got.LiveActivity[0].WorkItemID != "wi-1" {
		t.Fatalf("LiveActivity not projected: %+v", got.LiveActivity)
	}
	if !got.Truncated {
		t.Fatal("Truncated = false, want true")
	}
	if got.Limit != 100 {
		t.Fatalf("Limit = %d, want 100", got.Limit)
	}
}

// TestOperationsClonesSlicesSoCallerNeverAliasesReport verifies the returned
// slices are copies, not aliases of the caller's Report or activity slices --
// mutating the projection must never corrupt the source Report the way a
// shared-slice aggregate would.
func TestOperationsClonesSlicesSoCallerNeverAliasesReport(t *testing.T) {
	report := Report{
		StageSummaries: []StageSummary{{Stage: "reducer", Pending: 1}},
		DomainBacklogs: []DomainBacklog{{Domain: "workload_materialization", Outstanding: 1}},
	}
	activity := []LiveActivityRow{{WorkItemID: "wi-1"}}

	got := Operations(report, activity, false, 50)

	got.StageSummaries[0].Pending = 999
	got.DomainBacklogs[0].Outstanding = 999
	got.LiveActivity[0].WorkItemID = "mutated"

	if report.StageSummaries[0].Pending != 1 {
		t.Fatalf("mutating projection aliased report.StageSummaries: got %d", report.StageSummaries[0].Pending)
	}
	if report.DomainBacklogs[0].Outstanding != 1 {
		t.Fatalf("mutating projection aliased report.DomainBacklogs: got %d", report.DomainBacklogs[0].Outstanding)
	}
	if activity[0].WorkItemID != "wi-1" {
		t.Fatalf("mutating projection aliased the input activity slice: got %q", activity[0].WorkItemID)
	}
}

// TestOperationsHandlesEmptyLiveActivity verifies an empty in-flight set
// projects to a nil (not panicking, not falsely truncated) LiveActivity.
func TestOperationsHandlesEmptyLiveActivity(t *testing.T) {
	got := Operations(Report{}, nil, false, 100)

	if got.LiveActivity != nil {
		t.Fatalf("LiveActivity = %+v, want nil for empty activity", got.LiveActivity)
	}
	if got.Truncated {
		t.Fatal("Truncated = true, want false")
	}
}

// TestLiveActivityRowAge verifies Age computes a non-negative duration and
// never goes negative from clock skew between asOf and UpdatedAt.
func TestLiveActivityRowAge(t *testing.T) {
	asOf := time.Date(2026, 7, 12, 3, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		row  LiveActivityRow
		want time.Duration
	}{
		{
			name: "normal age",
			row:  LiveActivityRow{UpdatedAt: asOf.Add(-90 * time.Second)},
			want: 90 * time.Second,
		},
		{
			name: "zero UpdatedAt",
			row:  LiveActivityRow{},
			want: 0,
		},
		{
			name: "UpdatedAt after asOf (clock skew)",
			row:  LiveActivityRow{UpdatedAt: asOf.Add(5 * time.Second)},
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.row.Age(asOf); got != tt.want {
				t.Fatalf("Age() = %v, want %v", got, tt.want)
			}
		})
	}
}

var (
	_ *ActiveWorkSource                    = (*sdkstatus.ActiveWorkSource)(nil)
	_ *ActiveWorkSourceJSON                = (*sdkstatus.ActiveWorkSourceJSON)(nil)
	_ *AnswerNarrationStatus               = (*sdkstatus.AnswerNarrationStatus)(nil)
	_ *CoordinatorRecentFailures           = (*sdkstatus.CoordinatorRecentFailures)(nil)
	_ *CoordinatorSnapshot                 = (*sdkstatus.CoordinatorSnapshot)(nil)
	_ *DomainBacklog                       = (*sdkstatus.DomainBacklog)(nil)
	_ *DomainDeadLetter                    = (*sdkstatus.DomainDeadLetter)(nil)
	_ *FlowSummary                         = (*sdkstatus.FlowSummary)(nil)
	_ *GenerationHistorySnapshot           = (*sdkstatus.GenerationHistorySnapshot)(nil)
	_ *HTTPHandlerOptions                  = (*sdkstatus.HTTPHandlerOptions)(nil)
	_ *HealthSummary                       = (*sdkstatus.HealthSummary)(nil)
	_ *IndexRetirementReader               = (*sdkstatus.IndexRetirementReader)(nil)
	_ *InfraInventorySnapshot              = (*sdkstatus.InfraInventorySnapshot)(nil)
	_ *LiveActivityRow                     = (*sdkstatus.LiveActivityRow)(nil)
	_ *OperationsReport                    = (*sdkstatus.OperationsReport)(nil)
	_ *OperatorCollectorFamily             = (*sdkstatus.OperatorCollectorFamily)(nil)
	_ *OperatorControlPlane                = (*sdkstatus.OperatorControlPlane)(nil)
	_ *OperatorDeadLetters                 = (*sdkstatus.OperatorDeadLetters)(nil)
	_ *OperatorQueueView                   = (*sdkstatus.OperatorQueueView)(nil)
	_ *Options                             = (*sdkstatus.Options)(nil)
	_ *ProducerActivitySnapshot            = (*sdkstatus.ProducerActivitySnapshot)(nil)
	_ *QueueSnapshot                       = (*sdkstatus.QueueSnapshot)(nil)
	_ *RawSnapshot                         = (*sdkstatus.RawSnapshot)(nil)
	_ *Reader                              = (*sdkstatus.Reader)(nil)
	_ *ReadinessChecker                    = (*sdkstatus.ReadinessChecker)(nil)
	_ *RegistryCollectorSnapshot           = (*sdkstatus.RegistryCollectorSnapshot)(nil)
	_ *RegistryMetadataTargetCount         = (*sdkstatus.RegistryMetadataTargetCount)(nil)
	_ *Report                              = (*sdkstatus.Report)(nil)
	_ *RepositoryFreshnessGeneration       = (*sdkstatus.RepositoryFreshnessGeneration)(nil)
	_ *RepositoryFreshnessOutstanding      = (*sdkstatus.RepositoryFreshnessOutstanding)(nil)
	_ *RepositoryFreshnessPendingDomain    = (*sdkstatus.RepositoryFreshnessPendingDomain)(nil)
	_ *RepositoryFreshnessRetirement       = (*sdkstatus.RepositoryFreshnessRetirement)(nil)
	_ *RepositoryFreshnessSelection        = (*sdkstatus.RepositoryFreshnessSelection)(nil)
	_ *RepositoryFreshnessSharedEnrichment = (*sdkstatus.RepositoryFreshnessSharedEnrichment)(nil)
	_ *RepositoryFreshnessSnapshot         = (*sdkstatus.RepositoryFreshnessSnapshot)(nil)
	_ *RepositoryFreshnessStages           = (*sdkstatus.RepositoryFreshnessStages)(nil)
	_ *RepositoryFreshnessUnobservedPush   = (*sdkstatus.RepositoryFreshnessUnobservedPush)(nil)
	_ *RepositoryFreshnessVerdict          = (*sdkstatus.RepositoryFreshnessVerdict)(nil)
	_ *RepositorySelectionCounts           = (*sdkstatus.RepositorySelectionCounts)(nil)
	_ *RetirementSummary                   = (*sdkstatus.RetirementSummary)(nil)
	_ *RetryPolicySummary                  = (*sdkstatus.RetryPolicySummary)(nil)
	_ *ScopeActivitySnapshot               = (*sdkstatus.ScopeActivitySnapshot)(nil)
	_ *SnapshotMode                        = (*sdkstatus.SnapshotMode)(nil)
	_ *SnapshotSelection                   = (*sdkstatus.SnapshotSelection)(nil)
	_ *StageStatusCount                    = (*sdkstatus.StageStatusCount)(nil)
	_ *StageSummary                        = (*sdkstatus.StageSummary)(nil)
	_ *StatusReadAdmission                 = (*sdkstatus.StatusReadAdmission)(nil)
	_ *SupplyChainStuckPartialScope        = (*sdkstatus.SupplyChainStuckPartialScope)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status",
		Pins: map[string]sdklockstep.Pin{
			"ActiveWorkReasonDecode":                   {Local: ActiveWorkReasonDecode, SDK: sdkstatus.ActiveWorkReasonDecode, Want: "decode"},
			"ActiveWorkReasonFlagOff":                  {Local: ActiveWorkReasonFlagOff, SDK: sdkstatus.ActiveWorkReasonFlagOff, Want: "flag_off"},
			"ActiveWorkReasonFresh":                    {Local: ActiveWorkReasonFresh, SDK: sdkstatus.ActiveWorkReasonFresh, Want: "fresh"},
			"ActiveWorkReasonMissing":                  {Local: ActiveWorkReasonMissing, SDK: sdkstatus.ActiveWorkReasonMissing, Want: "missing"},
			"ActiveWorkReasonNotInstalled":             {Local: ActiveWorkReasonNotInstalled, SDK: sdkstatus.ActiveWorkReasonNotInstalled, Want: "not_installed"},
			"ActiveWorkReasonRowCount":                 {Local: ActiveWorkReasonRowCount, SDK: sdkstatus.ActiveWorkReasonRowCount, Want: "row_count"},
			"ActiveWorkReasonStale":                    {Local: ActiveWorkReasonStale, SDK: sdkstatus.ActiveWorkReasonStale, Want: "stale"},
			"ActiveWorkReasonVersion":                  {Local: ActiveWorkReasonVersion, SDK: sdkstatus.ActiveWorkReasonVersion, Want: "version"},
			"ActiveWorkSourceLastRow":                  {Local: ActiveWorkSourceLastRow, SDK: sdkstatus.ActiveWorkSourceLastRow, Want: "last_row"},
			"ActiveWorkSourceLive":                     {Local: ActiveWorkSourceLive, SDK: sdkstatus.ActiveWorkSourceLive, Want: "live"},
			"ActiveWorkSourceLiveFallback":             {Local: ActiveWorkSourceLiveFallback, SDK: sdkstatus.ActiveWorkSourceLiveFallback, Want: "live_fallback"},
			"ActiveWorkSourceModel":                    {Local: ActiveWorkSourceModel, SDK: sdkstatus.ActiveWorkSourceModel, Want: "model"},
			"ActiveWorkSourceZero":                     {Local: ActiveWorkSourceZero, SDK: sdkstatus.ActiveWorkSourceZero, Want: "zero"},
			"AnswerNarrationAvailable":                 {Local: AnswerNarrationAvailable, SDK: sdkstatus.AnswerNarrationAvailable, Want: "available"},
			"AnswerNarrationDisabled":                  {Local: AnswerNarrationDisabled, SDK: sdkstatus.AnswerNarrationDisabled, Want: "disabled"},
			"AnswerNarrationProviderUnavailable":       {Local: AnswerNarrationProviderUnavailable, SDK: sdkstatus.AnswerNarrationProviderUnavailable, Want: "provider_unavailable"},
			"AnswerNarrationReasonAvailable":           {Local: AnswerNarrationReasonAvailable, SDK: sdkstatus.AnswerNarrationReasonAvailable, Want: "available"},
			"AnswerNarrationReasonBudgetExhausted":     {Local: AnswerNarrationReasonBudgetExhausted, SDK: sdkstatus.AnswerNarrationReasonBudgetExhausted, Want: "budget_exhausted"},
			"AnswerNarrationReasonDisabledByDefault":   {Local: AnswerNarrationReasonDisabledByDefault, SDK: sdkstatus.AnswerNarrationReasonDisabledByDefault, Want: "disabled_by_default"},
			"AnswerNarrationReasonInvalidState":        {Local: AnswerNarrationReasonInvalidState, SDK: sdkstatus.AnswerNarrationReasonInvalidState, Want: "invalid_answer_narration_state"},
			"AnswerNarrationReasonPolicyDenied":        {Local: AnswerNarrationReasonPolicyDenied, SDK: sdkstatus.AnswerNarrationReasonPolicyDenied, Want: "policy_denied"},
			"AnswerNarrationReasonProviderUnavailable": {Local: AnswerNarrationReasonProviderUnavailable, SDK: sdkstatus.AnswerNarrationReasonProviderUnavailable, Want: "provider_unavailable"},
			"AnswerNarrationReasonTimeout":             {Local: AnswerNarrationReasonTimeout, SDK: sdkstatus.AnswerNarrationReasonTimeout, Want: "timeout"},
			"AnswerNarrationReasonUnsafeOutput":        {Local: AnswerNarrationReasonUnsafeOutput, SDK: sdkstatus.AnswerNarrationReasonUnsafeOutput, Want: "unsafe_output"},
			"AnswerNarrationRetentionMetadataOnly":     {Local: AnswerNarrationRetentionMetadataOnly, SDK: sdkstatus.AnswerNarrationRetentionMetadataOnly, Want: "metadata_only"},
			"AnswerNarrationUnavailable":               {Local: AnswerNarrationUnavailable, SDK: sdkstatus.AnswerNarrationUnavailable, Want: "unavailable"},
			"ClientCanceledEvent":                      {Local: ClientCanceledEvent, SDK: sdkstatus.ClientCanceledEvent, Want: "eshu.request.client_canceled"},
			"LoadFailureMessage":                       {Local: LoadFailureMessage, SDK: sdkstatus.LoadFailureMessage, Want: "load status report failed"},
			"MaxOperatorDriftCollectorFamilies":        {Local: MaxOperatorDriftCollectorFamilies, SDK: sdkstatus.MaxOperatorDriftCollectorFamilies, Want: 64},
			"MaxSupplyChainStuckPartialReasons":        {Local: MaxSupplyChainStuckPartialReasons, SDK: sdkstatus.MaxSupplyChainStuckPartialReasons, Want: 10},
			"RenderFailureMessage":                     {Local: RenderFailureMessage, SDK: sdkstatus.RenderFailureMessage, Want: "render status report failed"},
			"RepositoryFreshnessBehind":                {Local: RepositoryFreshnessBehind, SDK: sdkstatus.RepositoryFreshnessBehind, Want: "behind"},
			"RepositoryFreshnessBuilding":              {Local: RepositoryFreshnessBuilding, SDK: sdkstatus.RepositoryFreshnessBuilding, Want: "building"},
			"RepositoryFreshnessCurrent":               {Local: RepositoryFreshnessCurrent, SDK: sdkstatus.RepositoryFreshnessCurrent, Want: "current"},
			"RepositoryFreshnessNotSelected":           {Local: RepositoryFreshnessNotSelected, SDK: sdkstatus.RepositoryFreshnessNotSelected, Want: "not_selected"},
			"RepositoryFreshnessRetired":               {Local: RepositoryFreshnessRetired, SDK: sdkstatus.RepositoryFreshnessRetired, Want: "retired"},
			"RepositoryFreshnessRetiring":              {Local: RepositoryFreshnessRetiring, SDK: sdkstatus.RepositoryFreshnessRetiring, Want: "retiring"},
			"RepositoryFreshnessUnknown":               {Local: RepositoryFreshnessUnknown, SDK: sdkstatus.RepositoryFreshnessUnknown, Want: "unknown"},
			"RepositoryFreshnessUnobserved":            {Local: RepositoryFreshnessUnobserved, SDK: sdkstatus.RepositoryFreshnessUnobserved, Want: "unobserved"},
			"SnapshotModeSemanticOnly":                 {Local: SnapshotModeSemanticOnly, SDK: sdkstatus.SnapshotModeSemanticOnly, Want: "semantic_only"},
			"SnapshotModeStandard":                     {Local: SnapshotModeStandard, SDK: sdkstatus.SnapshotModeStandard, Want: ""},
			"StatusClientClosedRequest":                {Local: StatusClientClosedRequest, SDK: sdkstatus.StatusClientClosedRequest, Want: 499},
			"StatusReadAdmissionContractVersion":       {Local: StatusReadAdmissionContractVersion, SDK: sdkstatus.StatusReadAdmissionContractVersion, Want: "v0"},
			"SupplyChainStuckPartialDegradedAfter":     {Local: SupplyChainStuckPartialDegradedAfter, SDK: sdkstatus.SupplyChainStuckPartialDegradedAfter, Want: 24 * time.Hour},
		},
	})
}
