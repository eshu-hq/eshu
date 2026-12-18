// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestBuildContainerImageIdentityDecisionsCarriesSourceAnchors(t *testing.T) {
	t.Parallel()

	source := gitImageRefFact("git-tag", "registry.example.com/team/api:prod")
	source.ScopeID = "git-repository-scope:repo://example/api"
	source.Payload["workload_id"] = "workload:example-api"
	source.Payload["service_id"] = "service:example-api"

	decisions := BuildContainerImageIdentityDecisions([]facts.Envelope{
		source,
		ociTagFact("oci-tag", "prod", testContainerDigest, false, ""),
	})

	got := decisionsByRef(decisions)["registry.example.com/team/api:prod"]
	if !slices.Contains(got.SourceRepositoryIDs, "repo://example/api") {
		t.Fatalf("SourceRepositoryIDs = %#v, want repo://example/api", got.SourceRepositoryIDs)
	}
	if !slices.Contains(got.WorkloadIDs, "workload:example-api") {
		t.Fatalf("WorkloadIDs = %#v, want workload:example-api", got.WorkloadIDs)
	}
	if !slices.Contains(got.ServiceIDs, "service:example-api") {
		t.Fatalf("ServiceIDs = %#v, want service:example-api", got.ServiceIDs)
	}
}

type indexedScopeContentEntityStubLoader struct {
	stubContainerImageIdentityFactLoader
	indexedContentEntities []facts.Envelope
	indexedErr             error
	indexedCalls           [][2]string
}

func (l *indexedScopeContentEntityStubLoader) ListScopeContainerImageContentEntityFacts(
	_ context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	l.indexedCalls = append(l.indexedCalls, [2]string{scopeID, generationID})
	if l.indexedErr != nil {
		return nil, l.indexedErr
	}
	return append([]facts.Envelope(nil), l.indexedContentEntities...), nil
}

func TestContainerImageIdentityHandlerUsesIndexedScopeContentEntityLoaderForRepositoryScope(t *testing.T) {
	t.Parallel()

	repoScope := "git-repository-scope:repository:r_12993"
	gitEntity := gitImageRefFact("git-entity-1", "registry.example.com/team/api:prod")
	gitEntity.ScopeID = repoScope
	gitEntity.GenerationID = "gen-1"

	loader := &indexedScopeContentEntityStubLoader{
		stubContainerImageIdentityFactLoader: stubContainerImageIdentityFactLoader{
			active: []facts.Envelope{
				ociTagFact("oci-tag-1", "prod", testContainerDigest, false, ""),
			},
		},
		indexedContentEntities: []facts.Envelope{gitEntity},
	}
	writer := &recordingContainerImageIdentityWriter{}
	handler := ContainerImageIdentityHandler{
		FactLoader: loader,
		Writer:     writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12993-repo",
		ScopeID:      repoScope,
		GenerationID: "gen-1",
		SourceSystem: "git",
		Domain:       reducercontract.DomainContainerImageIdentity,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle() status = %q, want succeeded", result.Status)
	}
	if got, want := len(loader.indexedCalls), 1; got != want {
		t.Fatalf("indexed loader call count = %d, want %d", got, want)
	}
	if got, want := loader.indexedCalls[0], [2]string{repoScope, "gen-1"}; got != want {
		t.Fatalf("indexed loader call = %v, want %v", got, want)
	}
	if got, want := len(loader.kindCalls), 1; got != want {
		t.Fatalf("ListFactsByKind call count = %d, want %d", got, want)
	}
	if slices.Contains(loader.kindCalls[0], factload.FactKindContentEntity) {
		t.Fatalf("ListFactsByKind must exclude %q when indexed loader is wired; got %v", factload.FactKindContentEntity, loader.kindCalls[0])
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), strings.Join(containerImageIdentityNonContentEntityFactKinds(), ","); got != want {
		t.Fatalf("ListFactsByKind kinds = %q, want %q", got, want)
	}
	if got, want := writer.calls, 1; got != want {
		t.Fatalf("writer call count = %d, want %d", got, want)
	}
	if got := decisionsByRef(writer.write.Decisions)["registry.example.com/team/api:prod"]; got.Digest != testContainerDigest {
		t.Fatalf("resolved digest = %q, want %q", got.Digest, testContainerDigest)
	}
}

func TestContainerImageIdentityHandlerSkipsIndexedContentEntityLoaderForNonRepositoryScope(t *testing.T) {
	t.Parallel()

	loader := &indexedScopeContentEntityStubLoader{
		stubContainerImageIdentityFactLoader: stubContainerImageIdentityFactLoader{
			scopeFacts: []facts.Envelope{
				ociTagFact("oci-tag-1", "prod", testContainerDigest, false, ""),
			},
		},
	}
	writer := &recordingContainerImageIdentityWriter{}
	handler := ContainerImageIdentityHandler{
		FactLoader: loader,
		Writer:     writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12993-oci",
		ScopeID:      "oci-registry://registry.example.com/team/api",
		GenerationID: "gen-oci",
		SourceSystem: "oci_registry",
		Domain:       reducercontract.DomainContainerImageIdentity,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(loader.indexedCalls) != 0 {
		t.Fatalf("indexed loader calls = %v, want none for non-repository scope", loader.indexedCalls)
	}
	if got, want := strings.Join(loader.kindCalls[0], ","), strings.Join(containerImageIdentityFactKinds(), ","); got != want {
		t.Fatalf("ListFactsByKind kinds = %q, want %q", got, want)
	}
}

func TestContainerImageIdentityHandlerPropagatesIndexedContentEntityLoaderError(t *testing.T) {
	t.Parallel()

	boom := errors.New("db timeout")
	loader := &indexedScopeContentEntityStubLoader{
		indexedErr: boom,
	}
	writer := &recordingContainerImageIdentityWriter{}
	handler := ContainerImageIdentityHandler{
		FactLoader: loader,
		Writer:     writer,
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12993-err",
		ScopeID:      "git-repository-scope:repository:r_12993",
		GenerationID: "gen-1",
		SourceSystem: "git",
		Domain:       reducercontract.DomainContainerImageIdentity,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want %v", err, boom)
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 on load error", writer.calls)
	}
}

func TestContainerImageIdentityHandlerLogsLocalLoadMode(t *testing.T) {
	buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	repoScope := "git-repository-scope:repository:r_12993_log"
	loader := &indexedScopeContentEntityStubLoader{
		indexedContentEntities: []facts.Envelope{
			gitImageRefFact("git-entity-log", "registry.example.com/team/api:prod"),
		},
	}
	handler := ContainerImageIdentityHandler{
		FactLoader: loader,
		Writer:     &recordingContainerImageIdentityWriter{},
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-12993-log",
		ScopeID:      repoScope,
		GenerationID: "gen-1",
		SourceSystem: "git",
		Domain:       reducercontract.DomainContainerImageIdentity,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	logged := buf.String()
	for _, want := range []string{
		`msg="container image identity local facts loaded"`,
		"local_load_mode=indexed_content_entities",
		"local_facts_loaded=1",
		"duration_seconds=",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log output missing %q:\n%s", want, logged)
		}
	}
}
