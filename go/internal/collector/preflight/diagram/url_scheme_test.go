// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package diagram

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

// F2: RFC 2397 data: headers may carry whitespace after ';' and quoted
// parameter values before the payload comma.
func TestHasActiveDataURLRFC2397Headers(t *testing.T) {
	t.Parallel()

	active := []string{
		`data:text/html; charset=utf-8; base64,PHNjcmlwdD4=`,
		`data:image/svg+xml; charset=utf-8; base64,PHN2Zz4=`,
		`data:text/html;charset="utf-8",<script>alert(1)</script>`,
		`data:text/html; charset="utf-8"; base64,PHNjcmlwdD4=`,
		`data:text/html; charset=utf-8 ,PHNjcmlwdD4=`,
		`data:text/html ,PHNjcmlwdD4=`,
		`data:text/html ;base64,PHNjcmlwdD4=`,
		`data:text/html;foo="a,b",PHNjcmlwdD4=`,
		`click a "data:text/html; charset=utf-8; base64,PHNjcmlwdD4="`,
		`data:application/xhtml+xml;base64,PHh0bWw+`,
		`data:application/javascript;base64,YWxlcnQoMSk=`,
		`data:text/javascript,alert(1)`,
		`data:text/xml;base64,PHhtbD4=`,
		`data:application/xml,<?xml?>`,
		// Empty media type stays fail-closed (see url_scheme.go): the guard
		// does not rely on consumers applying the RFC 2397 text/plain default.
		`data:,PHNjcmlwdD4=`,
		`data:;base64,PHNjcmlwdD4=`,
		`data: ;base64,ignored data:text/html,blocked`,
		// NF4: '<', '>', and C0/0x7f bytes inside parameters do not
		// stop Fetch from splitting an active data: URL on the first ','.
		`data:text/html;a="<";base64,PHNjcmlwdD4=`,
		`data:text/html;a="<",<img src=x onerror=alert(1)>`,
		`data:text/html;a=">";base64,PHNjcmlwdD4=`,
		"data:text/html;a=\x01;base64,PHNjcmlwdD4=",
		"data:text/html;a=\x7f;base64,PHNjcmlwdD4=",
		// NF5: MIME Sniffing strips leading HTTP whitespace after
		// data:, so an explicit active MIME type there fails closed.
		`data: text/html;base64,PHNjcmlwdD4=`,
		`data: image/svg+xml;base64,PHN2Zz4=`,
		"data:\ttext/html,blocked",
		`data:  text/html ;base64,PHNjcmlwdD4=`,
		`data: text/html ;base64,PHNjcmlwdD4=`,
	}
	for _, in := range active {
		if !hasActiveDataURL(strings.ToLower(in)) {
			t.Errorf("hasActiveDataURL(%q) = false, want true", in)
		}
	}

	benign := []string{
		`data: value`,
		`data: key, value`,
		`data: foo, bar`,
		`data:`,
		`metadata:text/html,blocked`,
		`data:image/png; charset=utf-8; base64,iVBORw0KGgo=`,
		`data:image/png;charset="utf-8";base64,iVBORw0KGgo=`,
		`data:image/jpeg;base64,/9j/4AAQ`,
		`data:image/png ,iVBORw0KGgo=`,
		`data:image/png;foo="a,b",iVBORw0KGgo=`,
		`data:text/html and more, prose`,
		// Explicit inert media type: benign in the text scan (reference
		// attributes still reject every data: scheme).
		`data:text/plain,hello`,
		`data:text/plain; charset=utf-8,hello`,
		`data:text/html no comma here, prose follows`,
		`data:text/html;`,
		// NF2: non-MIME labels have no '/', so the script/html
		// fallback must not flag them.
		`data:html_report, v2`,
		`data:script_step, init`,
		// NF5: leading whitespace followed by prose, an empty media
		// type, or an explicit inert MIME type stays benign.
		`data: value, metadata: owner`,
		`data: html_report, v2`,
		`data: , foo`,
		`data: ;base64,ignored`,
		`data: ; base64, ignored`,
		`data: image/png;base64,iVBORw0KGgo=`,
		`data: text/plain,hello`,
		`data: `,
	}
	for _, in := range benign {
		if hasActiveDataURL(strings.ToLower(in)) {
			t.Errorf("hasActiveDataURL(%q) = true, want false", in)
		}
	}
}

// F1: delimiter-free repeated data: input must cost O(N), not O(N^2).
func TestHasActiveDataURLLinearOnAdversarialInput(t *testing.T) {
	t.Parallel()

	inputs := map[string]string{
		"repeated_data_scheme": strings.Repeat("data:", 104857),
		"header_no_comma":      "data:text/html;" + strings.Repeat("a", 500_000),
		"repeated_active_head": strings.Repeat("data:text/html;", 32768),
		"repeated_benign":      strings.Repeat("data: value ", 40000),
		"repeated_inert_semi":  strings.Repeat("data:image/png;", 32768),
		// NF1: an unclosed quote must not suppress the payload comma
		// search or make each candidate rescan the tail.
		"repeated_unclosed_quote": strings.Repeat(`data:text/html;a="`, 32768),
		// NF4/NF5: nested data: backtracks must advance monotonically.
		"repeated_nested_data":          strings.Repeat("data:foo=data:", 32768),
		"repeated_spaced_nested_data":   strings.Repeat("data: foo=data:", 32768),
		"repeated_spaced_empty_headers": strings.Repeat("data: ;", 32768),
	}
	for name, in := range inputs {
		start := time.Now()
		if hasActiveDataURL(in) {
			t.Errorf("%s: hasActiveDataURL = true, want false (no payload comma)", name)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("%s: took %v for %d bytes, want well under 1s (linear)", name, elapsed, len(in))
		}
	}
	// An active payload at the very end of a large benign run is still found.
	tail := strings.Repeat("data:image/png;base64,aaaa ", 10000) + "data:text/html,blocked"
	if !hasActiveDataURL(tail) {
		t.Error("hasActiveDataURL missed active payload after large benign run")
	}
}

// F3: WHATWG URL parsing strips leading/trailing C0 controls and internal
// ASCII tab/newline before scheme matching; XML character references expand
// to those bytes inside attribute values.
func TestClassifyReferenceNormalizesSchemeObfuscation(t *testing.T) {
	t.Parallel()

	active := []string{
		"java&#x09;script:alert(1)",
		"java&#9;script:alert(1)",
		"da&#x0a;ta:text/html,<script>alert(1)</script>",
		"vb&#x0d;script:msgbox(1)",
		"&#x09;javascript:alert(1)",
		"java\tscript:alert(1)",
		"da\nta:text/html,blocked",
		"vb\rscript:msgbox(1)",
		"\x01javascript:alert(1)",
		"\x00\x1fdata:text/html,blocked",
		"\x0bvbscript:msgbox(1)",
		" javascript:alert(1) ",
		"\x01\x02 javascript:alert(1)\x03",
	}
	for _, value := range active {
		rec := newTestRecorder()
		rec.classifyReference(value)
		if got := rec.finalize(); got.ActiveContentCount != 1 || got.Safe {
			t.Errorf("classifyReference(%q) = %#v, want one active-content hit", value, got)
		}
	}

	inert := []string{"java script:not-a-scheme", "data", "database:5432", "./javascript:notes.md"}
	for _, value := range inert {
		rec := newTestRecorder()
		rec.classifyReference(value)
		if got := rec.finalize(); got.ActiveContentCount != 0 {
			t.Errorf("classifyReference(%q) ActiveContentCount = %d, want 0", value, got.ActiveContentCount)
		}
	}
}

// F3/F4: entity-obfuscated schemes and xlink:href must fail closed through
// the production Preflight path, and inline text needs the same treatment.
func TestPreflightBlocksObfuscatedAndXlinkSchemes(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, sourceName, body string }{
		{"svg_href_tab_entity", "a.svg", `<svg><a href="java&#x09;script:alert(1)"><text>x</text></a></svg>`},
		{"svg_href_newline_entity_data", "a.svg", `<svg><a href="da&#x0a;ta:text/html,blocked"><text>x</text></a></svg>`},
		{"svg_href_cr_entity_vbscript", "a.svg", `<svg><a href="vb&#x0d;script:msgbox(1)"><text>x</text></a></svg>`},
		{"svg_xlink_javascript", "a.svg", `<svg xmlns:xlink="http://www.w3.org/1999/xlink"><a xlink:href="javascript:alert(1)"><text>x</text></a></svg>`},
		{"svg_xlink_data_html", "a.svg", `<svg xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="data:text/html;base64,PHNjcmlwdD4="/></svg>`},
		{"svg_xlink_entity_data", "a.svg", `<svg xmlns:xlink="http://www.w3.org/1999/xlink"><image xlink:href="da&#x09;ta:image/svg+xml;base64,PHN2Zz4="/></svg>`},
		{"svg_spaced_data_header_ref", "a.svg", `<svg><image href="data:image/svg+xml; charset=utf-8; base64,PHN2Zz4="/></svg>`},
		{"mermaid_tab_entity_text", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"java&#x09;script:alert(1)\"\n"},
		{"mermaid_named_tab_entity_text", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"java&Tab;script:alert(1)\"\n"},
		{"mermaid_spaced_data_click", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"data:text/html; charset=utf-8; base64,PHNjcmlwdD4=\"\n"},
		{"plantuml_newline_entity_text", "a.puml", "@startuml\nnote right: da&#x0a;ta:text/html,blocked\n@enduml\n"},
		{"excalidraw_spaced_data_link", "a.excalidraw", `{"elements":[{"link":"data:image/svg+xml; charset=utf-8; base64,PHN2Zz4="}]}`},
		{"excalidraw_quoted_data_link", "a.excalidraw", `{"elements":[{"link":"data:text/html;charset=\"utf-8\",x"}]}`},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := Preflight(context.Background(), tt.sourceName,
				bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if result.Safe || result.ActiveContentCount == 0 {
				t.Fatalf("result = %#v, want unsafe with active content", result)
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

// NF1: an unclosed quote in an active data: URL must not suppress the
// payload comma (Fetch splits on the first ','), and an inert or
// comma-less data: token must not swallow a later active data: URL on
// the same string.
func TestPreflightBlocksSwallowedActiveDataURLs(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, sourceName, body string }{
		{"excalidraw_unclosed_quote_base64", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\"x;base64,PHNjcmlwdD4="}]}`},
		{"excalidraw_unclosed_quote_markup", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\"x,<img src=x onerror=alert(1)>"}]}`},
		{"drawio_style_inert_then_active", "a.drawio", `<mxfile><diagram><mxGraphModel><root><mxCell id="1" style="image=data:image/png;x=data:text/html;base64,PHNjcmlwdD4="/></root></mxGraphModel></diagram></mxfile>`},
		{"svg_animate_values_inert_then_active", "a.svg", `<svg><a href="x"><animate attributeName="href" values="data:text/plain;charset=utf-8;data:text/html;base64,PHNjcmlwdD4="/></a></svg>`},
		{"plantuml_inert_then_active", "a.puml", "@startuml\nnote right: data:text/plain; see data:text/html;base64,PHNjcmlwdD4=\n@enduml\n"},
		{"plantuml_inert_quoted_then_active", "a.puml", "@startuml\nnote right: data:text/plain;a=\" data:text/html;base64,PHNjcmlwdD4=\n@enduml\n"},
		{"plantuml_colon_then_active", "a.puml", "@startuml\nnote right: data:foo:data:text/html;base64,PHNjcmlwdD4=\n@enduml\n"},
		{"plantuml_nested_after_equals", "a.puml", "@startuml\nnote right: data:foo=data:text/html;base64,PHNjcmlwdD4=\n@enduml\n"},
		{"plantuml_nested_after_slash", "a.puml", "@startuml\nnote right: data:/data:text/html;base64,PHNjcmlwdD4=\n@enduml\n"},
		{"mermaid_inert_click_then_active", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"data:text/plain;a= \" \"data:text/html;base64,PHNjcmlwdD4=\"\n"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := Preflight(context.Background(), tt.sourceName,
				bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if result.Safe || result.ActiveContentCount == 0 {
				t.Fatalf("result = %#v, want unsafe with active content", result)
			}
			assertWarning(t, result, WarningUnsupportedActiveContent)
		})
	}
}

// NF4: '<', '>', and C0 bytes inside the parameters of an active data:
// URL do not prevent Fetch from splitting on the first ','; NF5: leading
// HTTP whitespace after data: is stripped before MIME parsing, so an
// explicit active MIME type after it executes in browsers.
func TestPreflightBlocksParamTerminatorAndSpacedDataURLs(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, sourceName, body string }{
		{"excalidraw_param_lt_base64", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\"<\";base64,PHNjcmlwdD4="}]}`},
		{"excalidraw_param_lt_markup", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\"<\",<img src=x onerror=alert(1)>"}]}`},
		{"excalidraw_param_gt_base64", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\">\";base64,PHNjcmlwdD4="}]}`},
		{"excalidraw_param_c0_base64", "a.excalidraw", `{"elements":[{"link":"data:text/html;a=\u0001;base64,PHNjcmlwdD4="}]}`},
		{"svg_animate_values_param_lt_entity", "a.svg", `<svg><a href="x"><animate attributeName="href" values="data:text/html;a=&lt;;base64,PHNjcmlwdD4="/></a></svg>`},
		{"mermaid_click_param_c0", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"data:text/html;a=\x01;base64,PHNjcmlwdD4=\"\n"},
		{"excalidraw_spaced_html", "a.excalidraw", `{"elements":[{"link":"data: text/html;base64,PHNjcmlwdD4="}]}`},
		{"excalidraw_spaced_svg", "a.excalidraw", `{"elements":[{"link":"data: image/svg+xml;base64,PHN2Zz4="}]}`},
		{"mermaid_click_spaced_html", "a.mmd", "flowchart LR\nA[api]-->B[db]\nclick A \"data: text/html;base64,PHNjcmlwdD4=\"\n"},
		{"svg_animate_values_spaced_svg", "a.svg", `<svg><a href="x"><animate attributeName="href" values="data: image/svg+xml;base64,PHN2Zz4="/></a></svg>`},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := Preflight(context.Background(), tt.sourceName,
				bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if result.Safe || result.ActiveContentCount == 0 {
				t.Fatalf("result = %#v, want unsafe with active content", result)
			}
			assertWarning(t, result, WarningUnsupportedActiveContent)
		})
	}
}

// NF5: leading whitespace after data: followed only by prose or an empty
// media type is not an executable data: URL and must stay safe through
// the production Preflight path.
func TestPreflightSpacedBenignDataLabelsStaySafe(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, sourceName, body string }{
		{"plantuml_spaced_value_metadata", "a.puml", "@startuml\nnote right: data: value, metadata: owner\ncomponent API\n@enduml\n"},
		{"excalidraw_spaced_empty_comma", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data: , foo"}],"appState":{}}`},
		{"excalidraw_spaced_empty_semicolon", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data: ;base64,ignored"}],"appState":{}}`},
		{"mermaid_spaced_html_report", "a.mmd", "flowchart LR\nA[data: html_report, v2]-->B[db]\n"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := Preflight(context.Background(), tt.sourceName,
				bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if !result.Safe || result.ActiveContentCount != 0 {
				t.Fatalf("result = %#v, want safe for benign spaced data label", result)
			}
		})
	}
}

// NF2: normalizeSchemeText strips newlines, so multiline prose labels
// reach the media-type check without a '/'; they must stay safe.
func TestPreflightBenignNonMIMEDataLabelsStaySafe(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, sourceName, body string }{
		{"excalidraw_multiline_html_label", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data:\nhtml, css"}],"appState":{}}`},
		{"excalidraw_multiline_script_label", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data:\nscript, logs"}],"appState":{}}`},
		{"excalidraw_html_report_label", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data:html_report, v2"}],"appState":{}}`},
		{"excalidraw_script_step_label", "a.excalidraw", `{"type":"excalidraw","elements":[{"type":"text","text":"data:script_step, init"}],"appState":{}}`},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := Preflight(context.Background(), tt.sourceName,
				bytes.NewReader([]byte(tt.body)), int64(len(tt.body)), Options{})
			if err != nil {
				t.Fatalf("Preflight() error = %v, want nil", err)
			}
			if !result.Safe || result.ActiveContentCount != 0 {
				t.Fatalf("result = %#v, want safe for benign non-MIME data label", result)
			}
		})
	}
}
