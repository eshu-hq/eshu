// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package diagram

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPreflightAcceptsSafeDiagramMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
		wantFormat string
	}{
		{
			name:       "svg",
			sourceName: "architecture.svg",
			body:       `<svg xmlns="http://www.w3.org/2000/svg"><text>api</text><path d="M0 0"/></svg>`,
			wantFormat: FormatSVG,
		},
		{
			name:       "drawio",
			sourceName: "architecture.drawio",
			body:       `<mxfile><diagram><mxGraphModel><root><mxCell id="0"/></root></mxGraphModel></diagram></mxfile>`,
			wantFormat: FormatDrawIO,
		},
		{
			name:       "excalidraw",
			sourceName: "architecture.excalidraw",
			body:       `{"type":"excalidraw","elements":[{"type":"text","text":"api"}],"appState":{}}`,
			wantFormat: FormatExcalidraw,
		},
		{
			name:       "mermaid",
			sourceName: "architecture.mmd",
			body:       "flowchart LR\napi-->db\n",
			wantFormat: FormatMermaid,
		},
		{
			name:       "plantuml",
			sourceName: "architecture.puml",
			body:       "@startuml\ncomponent API\n@enduml\n",
			wantFormat: FormatPlantUML,
		},
		{
			name:       "d2",
			sourceName: "architecture.d2",
			body:       "api -> db\n",
			wantFormat: FormatD2,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if got := result.Format; got != tt.wantFormat {
				t.Fatalf("Format = %q, want %q", got, tt.wantFormat)
			}
			if !result.Safe {
				t.Fatalf("Safe = false, want true; warnings=%#v", result.Warnings)
			}
			if result.ElementCount == 0 {
				t.Fatal("ElementCount = 0, want bounded metadata counted")
			}
		})
	}
}

func TestPreflightClassifiesUnsupportedAndMalformed(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
		wantClass  WarningClass
	}{
		{name: "unsupported", sourceName: "architecture.vsdx", body: "ignored", wantClass: WarningUnsupportedFormat},
		{name: "malformed_xml", sourceName: "architecture.svg", body: "<svg><text>", wantClass: WarningMalformedXML},
		{name: "malformed_json", sourceName: "architecture.excalidraw", body: `{"elements":[`, wantClass: WarningMalformedJSON},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			assertWarning(t, result, tt.wantClass)
		})
	}
}

func TestPreflightClassifiesResourceLimits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
		options    Options
	}{
		{
			name:       "source_bytes",
			sourceName: "architecture.svg",
			body:       `<svg/>`,
			options:    Options{MaxSourceBytes: 2},
		},
		{
			name:       "xml_depth",
			sourceName: "architecture.svg",
			body:       `<svg><g><g><text>x</text></g></g></svg>`,
			options:    Options{MaxXMLJSONDepth: 2},
		},
		{
			name:       "xml_elements",
			sourceName: "architecture.svg",
			body:       `<svg><g/><g/><g/></svg>`,
			options:    Options{MaxElements: 2},
		},
		{
			name:       "json_depth",
			sourceName: "architecture.excalidraw",
			body:       `{"a":{"b":{"c":1}}}`,
			options:    Options{MaxXMLJSONDepth: 2},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), tt.options)
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			assertWarning(t, result, WarningResourceLimitExceeded)
		})
	}
}

func TestPreflightClassifiesUnsafeReferencesAndContent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
		want       []WarningClass
	}{
		{
			name:       "svg_active_and_external",
			sourceName: "architecture.svg",
			body:       `<svg><script>alert(1)</script><image href="https://example.invalid/icon.png"/></svg>`,
			want:       []WarningClass{WarningUnsupportedActiveContent, WarningExternalReferenceSkipped},
		},
		{
			name:       "xml_external_entity",
			sourceName: "architecture.drawio",
			body:       `<!DOCTYPE svg [<!ENTITY ext SYSTEM "https://example.invalid/entity">]><mxfile/>`,
			want:       []WarningClass{WarningUnsupportedRemoteInclude},
		},
		{
			name:       "json_external_and_sensitive",
			sourceName: "architecture.excalidraw",
			body:       `{"elements":[{"link":"https://example.invalid/ref","customData":{"credential_marker":"redacted"}}]}`,
			want:       []WarningClass{WarningExternalReferenceSkipped, WarningSensitiveValueRedacted},
		},
		{
			name:       "text_include_and_active",
			sourceName: "architecture.puml",
			body:       "@startuml\n!includeurl https://example.invalid/shared.puml\nnote right: javascript:blocked\n@enduml\n",
			want:       []WarningClass{WarningUnsupportedRemoteInclude, WarningUnsupportedActiveContent, WarningExternalReferenceSkipped},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			for _, class := range tt.want {
				assertWarning(t, result, class)
			}
		})
	}
}

func TestPreflightClassifiesCanceledContextAsTimeout(t *testing.T) {
	t.Parallel()

	body := `<svg><text>api</text></svg>`
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := Preflight(ctx, "architecture.svg", bytes.NewReader([]byte(body)), int64(len(body)), Options{})
	if err == nil {
		t.Fatal("Preflight() error = nil, want canceled context error")
	}
	assertWarning(t, result, WarningTimeout)
}

func TestPreflightResultJSONOmitsSourceAndDiagramText(t *testing.T) {
	t.Parallel()

	body := `<svg><text>member-name-must-not-leak</text><a href="https://example.invalid/link">x</a></svg>`
	result, err := Preflight(context.Background(), "private-source-name.svg", bytes.NewReader([]byte(body)), int64(len(body)), Options{})
	if err != nil {
		t.Fatalf("Preflight() error = %v, want nil", err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("Marshal() error = %v, want nil", err)
	}
	jsonText := string(encoded)
	for _, disallowed := range []string{"member-name-must-not-leak", "private-source-name", "example.invalid"} {
		if strings.Contains(jsonText, disallowed) {
			t.Fatalf("result JSON leaked %q: %s", disallowed, jsonText)
		}
	}
}

func TestPreflightBlocksActiveContentURLSchemes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
	}{
		{
			name:       "svg_href_data_text_html",
			sourceName: "architecture.svg",
			body:       `<svg><a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg=="><text>x</text></a></svg>`,
		},
		{
			name:       "svg_href_data_svg_xml",
			sourceName: "architecture.svg",
			body:       `<svg><image href="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="/></svg>`,
		},
		{
			name:       "svg_href_vbscript",
			sourceName: "architecture.svg",
			body:       `<svg><a href="vbscript:msgbox(1)"><text>x</text></a></svg>`,
		},
		{
			name:       "svg_src_data",
			sourceName: "architecture.svg",
			body:       `<svg><image src="data:text/html;base64,PHNjcmlwdD4="/></svg>`,
		},
		{
			name:       "svg_object_data_attribute",
			sourceName: "architecture.svg",
			body:       `<svg><object data="data:text/html;base64,PHNjcmlwdD4="/></svg>`,
		},
		{
			name:       "svg_href_mixed_case_data",
			sourceName: "architecture.svg",
			body:       `<svg><a href="DATA:text/html;base64,PHNjcmlwdD4="><text>x</text></a></svg>`,
		},
		{
			name:       "svg_href_mixed_case_vbscript",
			sourceName: "architecture.svg",
			body:       `<svg><a href="VbScript:msgbox(1)"><text>x</text></a></svg>`,
		},
		{
			name:       "svg_href_leading_whitespace_data",
			sourceName: "architecture.svg",
			body:       `<svg><a href="  data:text/html;base64,PHNjcmlwdD4="><text>x</text></a></svg>`,
		},
		{
			name:       "svg_href_leading_whitespace_javascript",
			sourceName: "architecture.svg",
			body:       `<svg><a href=" javascript:alert(1)"><text>x</text></a></svg>`,
		},
		{
			name:       "svg_src_leading_whitespace_vbscript",
			sourceName: "architecture.svg",
			body:       `<svg><image src="  vbscript:msgbox(1)"/></svg>`,
		},
		{
			name:       "drawio_href_data",
			sourceName: "architecture.drawio",
			body:       `<mxfile><diagram><mxGraphModel><root><mxCell id="1"><a href="data:text/html;base64,PHNjcmlwdD4="/></mxCell></root></mxGraphModel></diagram></mxfile>`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if result.Safe {
				t.Fatalf("Safe = true, want false for active-content URL scheme; result=%#v", result)
			}
			if result.ActiveContentCount == 0 {
				t.Fatalf("ActiveContentCount = 0, want > 0; result=%#v", result)
			}
			assertWarning(t, result, WarningUnsupportedActiveContent)
		})
	}
}

func TestClassifyReferenceBlocksActiveContentSchemes(t *testing.T) {
	t.Parallel()

	active := []string{
		"javascript:alert(1)",
		"data:text/html;base64,PHNjcmlwdD4=",
		"data:image/svg+xml;base64,PHN2Zz4=",
		"vbscript:msgbox(1)",
		"DATA:text/html,blocked",
		"VbScript:msgbox(1)",
		"JaVaScRiPt:alert(1)",
		"  data:text/html,blocked",
		" javascript:alert(1)",
		"\tvbscript:msgbox(1)",
		"\n data:text/html,blocked",
	}
	for _, value := range active {
		value := value
		t.Run("active/"+value, func(t *testing.T) {
			t.Parallel()

			rec := newTestRecorder()
			rec.classifyReference(value)
			result := rec.finalize()
			if result.ActiveContentCount != 1 {
				t.Fatalf("classifyReference(%q) ActiveContentCount = %d, want 1", value, result.ActiveContentCount)
			}
			if result.Safe {
				t.Fatalf("classifyReference(%q) Safe = true, want false", value)
			}
		})
	}

	inert := []string{"docs/guide.svg", "#fragment", "./local.png", "data", "database:5432"}
	for _, value := range inert {
		value := value
		t.Run("inert/"+value, func(t *testing.T) {
			t.Parallel()

			rec := newTestRecorder()
			rec.classifyReference(value)
			result := rec.finalize()
			if result.ActiveContentCount != 0 || !result.Safe {
				t.Fatalf("classifyReference(%q) = %#v, want safe with no active content", value, result)
			}
		})
	}
}

func TestPreflightScanTextBlocksVBScriptAndDataURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
	}{
		{
			name:       "plantuml_vbscript_note",
			sourceName: "architecture.puml",
			body:       "@startuml\nnote right: vbscript:msgbox(1)\n@enduml\n",
		},
		{
			name:       "excalidraw_data_url_link",
			sourceName: "architecture.excalidraw",
			body:       `{"elements":[{"link":"data:text/html;base64,PHNjcmlwdD4="}]}`,
		},
		{
			name:       "excalidraw_svg_data_url_link",
			sourceName: "architecture.excalidraw",
			body:       `{"elements":[{"link":"data:image/svg+xml;base64,PHN2Zz4="}]}`,
		},
		{
			name:       "mermaid_data_url_click",
			sourceName: "architecture.mmd",
			body:       "flowchart LR\nA[api]-->B[db]\nclick A \"data:text/html;base64,PHNjcmlwdD4=\"\n",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if result.Safe || result.ActiveContentCount == 0 {
				t.Fatalf("result = %#v, want unsafe with active content counted", result)
			}
			assertWarning(t, result, WarningUnsupportedActiveContent)
		})
	}
}

func TestPreflightBenignDataLabelsStaySafe(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		sourceName string
		body       string
	}{
		{
			name:       "mermaid_data_label",
			sourceName: "architecture.mmd",
			body:       "flowchart LR\nA[data: value]-->B[metadata: owner]\n",
		},
		{
			name:       "plantuml_data_note",
			sourceName: "architecture.puml",
			body:       "@startuml\nnote right: data: value, metadata: owner\ncomponent API\n@enduml\n",
		},
		{
			name:       "d2_data_label",
			sourceName: "architecture.d2",
			body:       "api: data: value\napi -> db\n",
		},
		{
			name:       "excalidraw_data_label",
			sourceName: "architecture.excalidraw",
			body:       `{"type":"excalidraw","elements":[{"type":"text","text":"data: value"}],"appState":{}}`,
		},
		{
			name:       "excalidraw_embedded_raster_image",
			sourceName: "architecture.excalidraw",
			body:       `{"type":"excalidraw","elements":[{"type":"image","fileId":"icon"}],"files":{"icon":{"mimeType":"image/png","dataURL":"data:image/png;base64,iVBORw0KGgo="}},"appState":{}}`,
		},
		{
			name:       "drawio_embedded_raster_image_style",
			sourceName: "architecture.drawio",
			body:       `<mxfile><diagram><mxGraphModel><root><mxCell id="1" style="image;image=data:image/png;base64,iVBORw0KGgo="/></root></mxGraphModel></diagram></mxfile>`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := Preflight(context.Background(), tt.sourceName, bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if !result.Safe || result.ActiveContentCount != 0 {
				t.Fatalf("result = %#v, want safe for benign data label", result)
			}
		})
	}
}

// newTestRecorder builds a recorder that classifies references in isolation,
// without the TrimSpace that classifyXMLStart applies to XML attributes.
func newTestRecorder() *recorder {
	result := Result{Safe: true}
	return &recorder{result: &result, seen: map[WarningClass]int{}}
}

func assertWarning(t *testing.T, result Result, class WarningClass) {
	t.Helper()

	for _, warning := range result.Warnings {
		if warning.Class == class && warning.Count > 0 {
			return
		}
	}
	t.Fatalf("missing warning %q in %#v", class, result.Warnings)
}
