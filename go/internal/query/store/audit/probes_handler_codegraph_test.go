// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// codeGraphHandlerProbes drives the code topic investigation and evidence
// citation routes and the symbol graph capabilities' language query route, each
// on a handler wired like production (probes_handler_wiring_test.go).
//
// The topic route (POST /api/v0/code/topics/investigate, CodeHandler) resolves
// its repository selector and then reads the code-topic statement
// (ContentReader.InvestigateCodeTopic). A request needs a topic or its query
// alias; an intent alone is refused before any read. A global topic and a
// query with an intent, a language and a later page skip the selector; a
// repository-selected topic runs it, and its
// name-selector variant (withNameSelector) falls back to the graph
// repository lookup, which is why code_search.topic_investigation declares
// graph (TestAuditCatchesTheTopicNameSelectorDeclaration).
//
// The citation route (POST /api/v0/evidence/citations, evidence.Handler)
// hydrates file handles by repository and path and entity handles by id from
// the content store, in one batch per kind. A packet that mixes both kinds
// (under a limit that keeps both handles) runs both batches in one request.
//
// The symbol graph capabilities (decorators, argument names, class methods)
// have no route of their own: their execute_language_query tool sends POST
// /api/v0/code/language-query, which the source credits to
// symbol_graph.language_entities, and class_methods' analyze_code_relationships
// sends the relationship, story, call-chain and dead-code routes. A probe here
// files each capability on the language query route its tool dispatches, so
// the tool replay audits every request shape those tools send against its
// declaration (TestToolReplayAuditsTheSymbolGraphDeclarations). The graph
// lookup reads the graph; the content read that answers the decorators,
// arguments and methods runs only for graph rows that carry an entity_id
// (language.Handler.enrichLanguageResultsByEntityID), so each probe also runs
// as an entity-hit variant (withLanguageEntityHit). The generic hitRow has no
// entity_id, so symbol_graph.language_entities gets the same variant here.
func codeGraphHandlerProbes() []handlerProbe {
	route := func(capability, variant, target, body string, build func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	const topic = "/api/v0/code/topics/investigate"
	const citations = "/api/v0/evidence/citations"
	const languageQuery = "/api/v0/code/language-query"
	decorated := route("symbol_graph.decorators", "decorated function", languageQuery, `{"language":"python","entity_type":"function","query":"handle","repo_id":"repository:r","limit":5}`, languageMount)
	arguments := route("symbol_graph.argument_names", "function arguments", languageQuery, `{"language":"python","entity_type":"function","query":"handle","repo_id":"repository:r","limit":5}`, languageMount)
	class := route("symbol_graph.class_methods", "class", languageQuery, `{"language":"python","entity_type":"class","query":"handle","repo_id":"repository:r","limit":5}`, languageMount)
	entities := route("symbol_graph.language_entities", "graph-backed function", languageQuery, `{"language":"go","entity_type":"function","query":"handle","repo_id":"repository:r"}`, languageMount)
	return []handlerProbe{
		route("code_search.topic_investigation", "global topic", topic, `{"topic":"retry backoff","limit":5}`, codeMount),
		route("code_search.topic_investigation", "repository selected topic", topic, `{"topic":"retry backoff","repo_id":"repository:r","limit":5}`, codeMount),
		route("code_search.topic_investigation", "query alias with intent, later page", topic, `{"query":"retry backoff","intent":"add retry backoff to the client","language":"go","limit":5,"offset":5}`, codeMount),
		route("evidence_citation.packet", "file handle", citations, `{"handles":[{"kind":"file","repo_id":"repository:r","relative_path":"a.go"}]}`, evidenceMount),
		route("evidence_citation.packet", "entity handle", citations, `{"handles":[{"kind":"entity","entity_id":"e1"}]}`, evidenceMount),
		route("evidence_citation.packet", "mixed handles", citations, `{"question":"why","handles":[{"repo_id":"repository:r","relative_path":"a.go","start_line":1,"end_line":3},{"entity_id":"e1"}],"limit":2}`, evidenceMount),
		decorated, withLanguageEntityHit(decorated, "Function", "python"),
		arguments, withLanguageEntityHit(arguments, "Function", "python"),
		class, withLanguageEntityHit(class, "Class", "python"),
		withLanguageEntityHit(entities, "Function", "go"),
	}
}

// codeMount builds the code handler under the production profile.
func codeMount(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
	return wiredCodeHandler(sql, graph, "")
}

// withLanguageEntityHit returns the probe with its graph recorder answering
// every statement with one hitRow that also carries the entity_id, label and
// language the language query Cypher returns, so the handler's id-anchored
// content enrichment runs.
func withLanguageEntityHit(p handlerProbe, label, language string) handlerProbe {
	return handlerProbe{p.capability, p.variant + ", entity hit", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		graph.Rows = func(string) []map[string]any {
			row := hitRow()
			row["entity_id"], row["labels"], row["language"] = "e1", []any{label}, language
			return []map[string]any{row}
		}
		return p.run(ctx, sql, graph)
	}}
}
