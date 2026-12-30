// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/commitfacts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// Commit-listener operator variables. The registry declares them
// (go/internal/env/registry); this file reads them. Unset ESHU_COMMIT_LISTEN
// keeps the listener dark.
const (
	commitEnvListen       = "ESHU_COMMIT_LISTEN"
	commitEnvManifestPath = "ESHU_COMMIT_MANIFEST_PATH"
	commitEnvGrantsPath   = "ESHU_COMMIT_GRANTS_PATH"
	commitEnvClaimPlane   = "ESHU_COMMIT_CLAIM_PLANE_URL"
	commitEnvSourceSystem = "ESHU_COMMIT_SOURCE_SYSTEM"
	commitEnvScopeKind    = "ESHU_COMMIT_SCOPE_KIND"
	commitEnvInstanceID   = "ESHU_COMMIT_INSTANCE_ID"
	commitEnvRoutesPath   = "ESHU_COMMIT_ROUTES_PATH"
)

// commitListenerClaimPlaneTimeout bounds one claim-plane call the listener
// makes. It matches the store fence's per-pin bound
// (DefaultClaimFencePinAttemptTimeout), so whichever fires first, a hung
// plane is a failed attempt, never a stuck commit.
const commitListenerClaimPlaneTimeout = 10 * time.Second

// Commit-listener HTTP server timeouts (#13181).
// commitListenerReadTimeout bounds the 4.06 MiB MaxCommitBodyBytes request
// body against stalled-body connection pinning. commitListenerWriteTimeout
// sits strictly between commitfacts.DefaultCommitHandlerTimeout (60s) and
// the satellite proxy CommitForwardTimeout (120s), so an overrun commit still
// returns 500 before the proxy times out while a wedged response never holds
// a socket open indefinitely.
const (
	commitListenerReadHeaderTimeout = 10 * time.Second
	commitListenerReadTimeout       = 30 * time.Second
	commitListenerWriteTimeout      = commitfacts.DefaultCommitHandlerTimeout + 30*time.Second
	commitListenerIdleTimeout       = 120 * time.Second
)

// commitListenerConfig carries one fully-validated commit-listener wiring.
// A nil *commitListenerConfig means the lane is dark: the operator set no
// listener address, so nothing is served and no commit traffic is possible.
type commitListenerConfig struct {
	listenAddr    string
	manifestPath  string
	grantsPath    string
	claimPlaneURL string
	sourceSystem  string
	scopeKind     scope.ScopeKind
	instanceID    string
	// routesPath selects multi-instance mode (commit_listener_routes.go):
	// when set, the single-instance fields above stay empty and every
	// route comes from the JSON file it names.
	routesPath string
}

// commitListenerConfigFromEnv reads the commit-listener contract: unset
// ESHU_COMMIT_LISTEN returns nil (the lane stays dark); a set address
// requires every companion variable and a literal listen endpoint. Any
// half-wired or malformed contract fails closed before anything serves,
// except ESHU_COMMIT_SCOPE_KIND, which is presence-checked only: an
// unlisted spelling passes startup and is refused per-request by the
// admission match. There is no closed kind list in-repo
// (IngestionScope.Validate admits any non-blank kind), so startup cannot
// tell a typo from a kind added after this binary was built; the same
// presence-only check shipped in the pre-split monolith listener.
func commitListenerConfigFromEnv(getenv func(string) string) (*commitListenerConfig, error) {
	if getenv == nil {
		return nil, nil
	}
	listenAddr := strings.TrimSpace(getenv(commitEnvListen))
	if listenAddr == "" {
		return nil, nil
	}
	if err := validateCommitListenAddr(listenAddr); err != nil {
		return nil, err
	}
	if routesPath := strings.TrimSpace(getenv(commitEnvRoutesPath)); routesPath != "" {
		return commitRoutesListenerConfig(getenv, listenAddr, routesPath)
	}
	cfg := &commitListenerConfig{listenAddr: listenAddr}
	// Fixed declaration order: the missing-variable error must read the
	// same every run, so companions are collected from an ordered slice,
	// never a map range.
	ordered := []struct {
		env    string
		assign *string
	}{
		{commitEnvManifestPath, &cfg.manifestPath},
		{commitEnvGrantsPath, &cfg.grantsPath},
		{commitEnvClaimPlane, &cfg.claimPlaneURL},
		{commitEnvSourceSystem, &cfg.sourceSystem},
		{commitEnvInstanceID, &cfg.instanceID},
	}
	var missing []string
	for _, field := range ordered {
		value := strings.TrimSpace(getenv(field.env))
		if value == "" && field.env != commitEnvGrantsPath {
			missing = append(missing, field.env)
			continue
		}
		*field.assign = value
	}
	if raw := strings.TrimSpace(getenv(commitEnvScopeKind)); raw == "" {
		missing = append(missing, commitEnvScopeKind)
	} else {
		cfg.scopeKind = scope.ScopeKind(raw)
	}
	if len(missing) > 0 {
		// Sorted so the error reads the same every run no matter which
		// companions are missing.
		sort.Strings(missing)
		return nil, fmt.Errorf(
			"commit listener %s requires %s to be set",
			commitEnvListen,
			strings.Join(missing, ", "),
		)
	}
	if err := validateCommitClaimPlaneURL(cfg.claimPlaneURL); err != nil {
		return nil, err
	}
	return cfg, nil
}

// validateCommitListenAddr admits only the endpoints the satellite proxy
// dials: an empty host (all interfaces) or a literal IP with a valid port.
// Hostnames are refused: they would resolve at dial time to an endpoint the
// deployment never reviewed.
func validateCommitListenAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("commit listener %s: invalid listen address %q: %w", commitEnvListen, addr, err)
	}
	if strings.TrimSpace(host) != "" && net.ParseIP(strings.Trim(host, "[]")) == nil {
		return fmt.Errorf(
			"commit listener %s: host must be empty or a literal IP, got %q",
			commitEnvListen,
			host,
		)
	}
	portNum, err := strconv.Atoi(strings.TrimSpace(port))
	if err != nil || portNum < 1 || portNum > 65535 {
		return fmt.Errorf("commit listener %s: invalid port %q", commitEnvListen, port)
	}
	return nil
}

// validateCommitClaimPlaneURL admits only a bare base URL: http or https
// with a host and no user info, path, query, or fragment. Anything else
// fails startup closed instead of fencing commits against the wrong plane.
func validateCommitClaimPlaneURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("commit listener %s: invalid claim-plane URL %q: %w", commitEnvClaimPlane, raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf(
			"commit listener %s: claim-plane URL scheme must be http or https, got %q",
			commitEnvClaimPlane,
			parsed.Scheme,
		)
	}
	if parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf(
			"commit listener %s: claim-plane URL must be a bare base URL with no user, path, query, or fragment",
			commitEnvClaimPlane,
		)
	}
	if path := strings.TrimSuffix(parsed.Path, "/"); path != "" {
		return fmt.Errorf(
			"commit listener %s: claim-plane URL must carry no path, got %q",
			commitEnvClaimPlane,
			parsed.Path,
		)
	}
	return nil
}

// loadCommitGrants decodes the single-instance producer-grants file, so
// its errors name ESHU_COMMIT_GRANTS_PATH for the operator.
func loadCommitGrants(path string) ([]component.ProducerGrant, error) {
	return loadCommitGrantsFromPath(path, commitEnvGrantsPath)
}

// loadCommitGrantsFromPath decodes the optional producer-grants file:
// either a bare JSON array of grants or an object holding them under
// "grants". An object without the "grants" key fails closed instead of
// decoding to zero grants silently. An empty path pairs nothing, so
// namespaced-only manifests need no file. The label is the
// operator-facing name of the setting that supplied the path
// (ESHU_COMMIT_GRANTS_PATH in single-instance mode, grants_path in
// routes mode), so a failure points at the contract being fixed.
func loadCommitGrantsFromPath(path, label string) ([]component.ProducerGrant, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied config path, same trust as the manifest path.
	if err != nil {
		return nil, fmt.Errorf("commit listener %s: read grants: %w", label, err)
	}
	var grants []component.ProducerGrant
	if err := json.Unmarshal(raw, &grants); err == nil {
		return grants, nil
	}
	var wrapped struct {
		Grants []component.ProducerGrant `json:"grants"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, fmt.Errorf("commit listener %s: decode grants: %w", label, err)
	}
	var shape map[string]json.RawMessage
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil, fmt.Errorf("commit listener %s: decode grants: %w", label, err)
	}
	if _, ok := shape["grants"]; !ok {
		return nil, fmt.Errorf("commit listener %s: decode grants: object holds no %q key", label, "grants")
	}
	return wrapped.Grants, nil
}

// newCommitListenerMux builds the serving mux for POST
// /workflow.v1/CommitClaimFacts from one validated bundle: the claim-plane
// client the fence probes, the fenced committer that persists, and the
// manifest plus grants admission checks results against. The route comes
// from the shared protocol table, never a local literal, so the listener
// serves exactly the operation the released satellite proxy forwards to.
func newCommitListenerMux(
	store collector.ClaimControlStore,
	committer collector.Committer,
	manifest component.Manifest,
	grants []component.ProducerGrant,
	sourceSystem string,
	scopeKind scope.ScopeKind,
	instanceID string,
) (*http.ServeMux, error) {
	handler, err := commitfacts.NewCommitHandler(commitfacts.CommitHandlerConfig{
		Manifest:            manifest,
		Grants:              grants,
		SourceSystem:        sourceSystem,
		ScopeKind:           scopeKind,
		CollectorInstanceID: instanceID,
		ControlStore:        store,
		Committer:           committer,
	})
	if err != nil {
		return nil, fmt.Errorf("commit listener: %w", err)
	}
	return commitfacts.NewCommitClaimFactsMux(handler), nil
}

// buildCommitListenerMux wires the production commit bundle: the optional
// grants and the manifest from their files, the claim-plane client the
// fence probes and pins through, and the ingestion store with its
// claim-plane fence. Grants load first so the manifest validates against
// them: a core-owned kind with a covering grant starts, without one it
// fails closed. The fence pairing is unconditional: a claim the plane
// holds cannot commit through the in-tree path, so the store always
// fences on the same client that serves as the control store.
func buildCommitListenerMux(
	cfg *commitListenerConfig,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*http.ServeMux, error) {
	if cfg.routesPath != "" {
		return buildCommitListenerRoutesMux(cfg, database, instruments, logger)
	}
	grants, err := loadCommitGrants(cfg.grantsPath)
	if err != nil {
		return nil, err
	}
	manifest, err := component.LoadManifestWithGrants(cfg.manifestPath, grants)
	if err != nil {
		return nil, fmt.Errorf("commit listener %s: %w", commitEnvManifestPath, err)
	}
	planeClient := claimplane.NewClaimPlaneClient(
		cfg.claimPlaneURL,
		&http.Client{Timeout: commitListenerClaimPlaneTimeout},
	)
	store := pgingestion.NewIngestionStore(database)
	store.ClaimPlane = &pgingestion.ClaimPlaneFence{Pinner: planeClient}
	store.Logger = logger
	store.Instruments = instruments
	return newCommitListenerMux(
		planeClient,
		store,
		manifest,
		grants,
		cfg.sourceSystem,
		cfg.scopeKind,
		cfg.instanceID,
	)
}

// preparedCommitListener is one validated, fully wired commit lane that
// has not bound its socket yet. Preparing it before the ingester builds
// its collector/projector service keeps a half-wired ESHU_COMMIT_*
// contract fail-closed: the process refuses to claim work it could not
// accept commits for.
type preparedCommitListener struct {
	cfg             *commitListenerConfig
	mux             *http.ServeMux
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

// prepareCommitListener reads the listener contract and, when enabled,
// wires the commit bundle over the ingester's primary Postgres handle.
// A nil listener with a nil error means the lane is dark (an unset
// ESHU_COMMIT_LISTEN). Starting is deferred to start so configuration
// and manifest failures surface before any runner claims work.
func prepareCommitListener(
	getenv func(string) string,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*preparedCommitListener, error) {
	cfg, err := commitListenerConfigFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, nil
	}
	mux, err := buildCommitListenerMux(cfg, database, instruments, logger)
	if err != nil {
		return nil, err
	}
	return &preparedCommitListener{
		cfg:             cfg,
		mux:             mux,
		logger:          logger,
		shutdownTimeout: ingesterShutdownTimeout(getenv),
	}, nil
}

// start serves the prepared mux on its own goroutine and reports the
// terminal error on the returned channel. A nil prepared listener
// returns a nil channel, so a dark lane never completes a select.
func (p *preparedCommitListener) start(ctx context.Context) <-chan error {
	if p == nil {
		return nil
	}
	ch := make(chan error, 1)
	go func() {
		ch <- runCommitListener(ctx, p.cfg, p.mux, p.logger, p.shutdownTimeout)
	}()
	return ch
}

const defaultIngesterShutdown = 30 * time.Second

// ingesterShutdownTimeout reads the graceful drain deadline shared by
// the ingester-hosted intake listeners (ESHU_API_SHUTDOWN_TIMEOUT),
// defaulting to 30s on unset or invalid input.
func ingesterShutdownTimeout(getenv func(string) string) time.Duration {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("ESHU_API_SHUTDOWN_TIMEOUT")); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				return d
			}
		}
	}
	return defaultIngesterShutdown
}

// listenerServeFailed reports whether a Serve/ListenAndServe return must
// fail the process. http.ErrServerClosed is the clean shutdown path.
func listenerServeFailed(err error) bool {
	return err != nil && !errors.Is(err, http.ErrServerClosed)
}

// newCommitListenerServer constructs the :8089 CommitClaimFacts HTTP server
// with bounded read, write, and idle timeouts (#13181).
func newCommitListenerServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: commitListenerReadHeaderTimeout,
		ReadTimeout:       commitListenerReadTimeout,
		WriteTimeout:      commitListenerWriteTimeout,
		IdleTimeout:       commitListenerIdleTimeout,
	}
}

// runCommitListener serves the commit mux until the process context ends,
// then drains gracefully under the shared shutdown deadline. It maps the
// expected closed-server error to nil so a graceful stop is not a failure.
func runCommitListener(
	ctx context.Context,
	cfg *commitListenerConfig,
	handler http.Handler,
	logger *slog.Logger,
	shutdownTimeout time.Duration,
) error {
	server := newCommitListenerServer(cfg.listenAddr, handler)
	logger.Info("commit listener listening",
		telemetry.EventAttr("runtime.commit_listener.listening"),
		slog.String("addr", cfg.listenAddr),
	)
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()
		return server.Shutdown(shutdownCtx)
	case err := <-errCh:
		if !listenerServeFailed(err) {
			return nil
		}
		return err
	}
}
