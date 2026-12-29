// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/github/app"
	"github.com/eshu-hq/eshu/go/internal/collector/sdk"
	"github.com/eshu-hq/eshu/go/internal/contract/vulnsource"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// HostMintedGitHubTokenKey is the stdio Request.Config key carrying a
// host-minted GitHub App installation token for one claim. The host sets it
// per claim when Config.TokenProvider is configured and the claimed target
// opts in via auth_mode host_minted; the satellite spends it
// as its Bearer [REDACTED] never reads the App private key. Static activation
// config must not define this key when a provider is set: NewSource rejects
// that combination fail-closed. Without a provider the key is never set and
// the static config (including token_env) passes through untouched.
//
// Wire shape per arbiter ruling on #9182: an object {token, scope_id} under
// the top-level config object, not a bare string, so optional fields can be
// added later without a breaking change. The satellite must reject a missing
// key, an empty token, or a scope_id mismatch terminal.
const HostMintedGitHubTokenKey = "host_github_app_token" // #nosec G101 -- names the stdio config key, not a credential value; no secret material here

// HostMintedAuthMode is the per-target auth_mode value that opts one claim
// into host-minted tokens (eshu-hq/eshu#10483, candidate (a)): only the
// activation config's targets entry whose scope_id equals the claimed scope
// and whose auth_mode is exactly this value mints. Every other claim keeps
// the static path and the provider is never consulted, so a non-opted-in
// claim spends nothing on GitHub.
const HostMintedAuthMode = "host_minted"

// hostMintOptedIn reports whether the claimed scope opts into host-minted
// tokens: the activation config's targets list holds an entry whose scope_id
// equals scopeID and whose auth_mode is exactly HostMintedAuthMode. Any other
// shape (no targets list, no entry for the scope, a different auth_mode, or a
// non-map entry) returns false, keeping the claim on the static path. The
// first entry matching the scope decides, so the predicate reads in list
// order and never mints on an ambiguous later duplicate.
//
// A coordinator-minted GHSA window scope with no exact entry inherits its
// anchor's verdict (eshu-hq/eshu#10533): when no entry names the window scope
// itself and vulnsource.GHSAStreamScopeID resolves an anchor, the same
// first-match rule runs against the anchor scope id. A configured window entry
// still decides first, and a parser-rejected lookalike inherits nothing.
func hostMintOptedIn(config map[string]any, scopeID string) bool {
	raw, ok := config["targets"]
	if !ok {
		return false
	}
	entries, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, entry := range entries {
		target, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		scope, _ := target["scope_id"].(string)
		if scope != scopeID {
			continue
		}
		mode, _ := target["auth_mode"].(string)
		return mode == HostMintedAuthMode
	}
	anchor, ok := vulnsource.GHSAStreamScopeID(scopeID)
	if !ok {
		return false
	}
	for _, entry := range entries {
		target, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		scope, _ := target["scope_id"].(string)
		if scope != anchor {
			continue
		}
		mode, _ := target["auth_mode"].(string)
		return mode == HostMintedAuthMode
	}
	return false
}

// TokenProvider mints one GitHub App installation token for a claimed work
// item. The host owns the App credentials: implementations close over the App
// ID, installation mapping, and private key host-side (for example by calling
// app.MintInstallationToken) and return only the minted token, so the key
// never crosses the stdio boundary. It receives the claimed item so one
// provider can select the installation per target (per scope ID) instead of
// needing one Source per installation.
//
// A returned error is classified by classifyTokenProviderError: bounded
// github/app faults keep their chain, while any other provider error is
// replaced by a bounded terminal denial so unbounded third-party text never
// reaches logs or status records. Implementations must not return the token,
// key, or credential in the error.
type TokenProvider func(ctx context.Context, item workflow.WorkItem) (string, error)

// AppTokenProviderConfig configures NewAppTokenProvider. AppID and PrivateKey
// are the host-owned GitHub App credentials; they never cross the stdio
// boundary. Installations maps a claimed scope ID to the installation that
// serves it, so one provider covers every planned caller without one Source
// per installation. A key starting with
// scannercomponent.InstallationOwnerKeyPrefix ("github-owner:<host>/<owner>")
// instead serves a derived scope, whose id cannot be listed ahead of time;
// InstallationKey resolves a claim to such a key. BaseURL overrides the GitHub REST base (empty means the
// production default); HTTPClient overrides the mint transport (nil means a
// 15-second client) and exists as a test seam.
type AppTokenProviderConfig struct {
	AppID         string
	PrivateKey    string
	Installations map[string]string
	// InstallationKey is consulted only after an exact scope match and the
	// GHSA window-anchor fallback both miss. Nil keeps the exact-match plus
	// anchor table as the whole rule.
	InstallationKey InstallationKeyResolver
	BaseURL         string
	HTTPClient      *http.Client
}

// NewAppTokenProvider builds the production TokenProvider: per claim it
// selects the installation for the claimed scope ID, for the anchor of a
// coordinator-minted GHSA window scope (eshu-hq/eshu#10533), or for the key
// InstallationKey resolves for a derived scope, and mints one short-lived
// installation token with app.MintInstallationToken. An unknown scope fails
// closed with a bounded *app.ConfigError (terminal auth_denied downstream);
// the App key stays host-side and only the minted token crosses to the
// satellite. The minted token keeps the claimed WINDOW scope id: the anchor
// only selects the installation.
func NewAppTokenProvider(cfg AppTokenProviderConfig) (TokenProvider, error) {
	appID := strings.TrimSpace(cfg.AppID)
	privateKey := strings.TrimSpace(cfg.PrivateKey)
	if appID == "" || privateKey == "" {
		return nil, app.NewConfigError("github app token provider requires an app id and a private key")
	}
	if len(cfg.Installations) == 0 {
		return nil, app.NewConfigError("github app token provider requires at least one installation")
	}
	installations := make(map[string]string, len(cfg.Installations))
	for scopeID, installationID := range cfg.Installations {
		scopeID = strings.TrimSpace(scopeID)
		installationID = strings.TrimSpace(installationID)
		if scopeID == "" || installationID == "" {
			return nil, app.NewConfigError("github app token provider requires non-blank scope and installation ids")
		}
		installations[reservedOwnerKey(scopeID)] = installationID
	}
	return func(ctx context.Context, item workflow.WorkItem) (string, error) {
		scopeID := strings.TrimSpace(item.ScopeID)
		installationID, ok := installations[scopeID]
		if !ok {
			if anchor, anchorOK := vulnsource.GHSAStreamScopeID(scopeID); anchorOK {
				installationID, ok = installations[anchor]
			}
		}
		if !ok && cfg.InstallationKey != nil {
			key, err := cfg.InstallationKey(ctx, item)
			if err != nil {
				return "", installationKeyError(err)
			}
			if key != "" {
				installationID, ok = installations[key]
			}
		}
		if !ok {
			return "", app.NewConfigError("no github app installation for this claim scope")
		}
		return app.MintInstallationToken(ctx, app.Config{
			BaseURL:        cfg.BaseURL,
			AppID:          appID,
			InstallationID: installationID,
			PrivateKey:     privateKey,
			HTTPClient:     cfg.HTTPClient,
		})
	}, nil
}

// mintHostToken runs the Source's provider for one claim. A nil provider
// returns "" with no error, leaving the static config untouched.
func (s *Source) mintHostToken(ctx context.Context, item workflow.WorkItem) (string, error) {
	if s.tokenProvider == nil {
		return "", nil
	}
	token, err := s.tokenProvider(ctx, item)
	if err != nil {
		return "", classifyTokenProviderError(err)
	}
	if strings.TrimSpace(token) == "" {
		return "", extensionFailure{
			class:    string(sdk.FailureAuthDenied),
			reason:   HostFailureReasonTokenMint,
			terminal: true,
			cause:    errors.New("github app token provider returned no token"),
		}
	}
	return token, nil
}

// injectHostToken sets the minted token on a per-claim request config clone.
// A present key fails closed: construction already rejects the combination,
// so this only fires on a mutated clone. The value is the arbiter-ruled
// object {token, scope_id}; the key is host-owned and reserved.
func injectHostToken(config map[string]any, token, scopeID string) (map[string]any, error) {
	if _, reserved := config[HostMintedGitHubTokenKey]; reserved {
		return nil, extensionFailure{
			class:    string(sdk.FailureTerminal),
			reason:   HostFailureReasonTokenMint,
			terminal: true,
			cause:    errors.New("extension config must not define the host-minted token key"),
		}
	}
	if config == nil {
		config = make(map[string]any, 1)
	}
	config[HostMintedGitHubTokenKey] = map[string]any{
		"token":    token,
		"scope_id": scopeID,
	}
	return config, nil
}

// classifyTokenProviderError maps a mint failure onto the bounded claim
// failure vocabulary without carrying credentials: an unknown installation,
// revoked credentials, or misconfiguration is a terminal denial (no retry
// storm); an outlasted transient or rate limit stays retryable with the
// provider's backoff; a cancelled context stays retryable. It mirrors the
// in-process mapping in securityalerts.classifyMintError so both runtimes
// classify the same fault the same way.
func classifyTokenProviderError(err error) extensionFailure {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return extensionFailure{
			class:  string(sdk.FailureRetryable),
			reason: HostFailureReasonTokenMint,
			cause:  err,
		}
	}
	var retryable *app.RetryableError
	if errors.As(err, &retryable) {
		class := retryable.Class
		if strings.TrimSpace(class) == "" {
			class = string(sdk.FailureRetryable)
		}
		return extensionFailure{
			class:  class,
			reason: HostFailureReasonTokenMint,
			// Clamp to the documented MaxRetryAfterDelay invariant: a
			// custom provider must not hide a work item past the cap.
			retryAfter: min(max(retryable.RetryAfter, 0), MaxRetryAfterDelay),
			cause:      err,
		}
	}
	var denied *app.AuthDeniedError
	if errors.As(err, &denied) {
		return extensionFailure{
			class:    string(sdk.FailureAuthDenied),
			reason:   HostFailureReasonTokenMint,
			terminal: true,
			cause:    err,
		}
	}
	var notFound *app.NotFoundError
	if errors.As(err, &notFound) {
		return extensionFailure{
			class:    string(sdk.FailureAuthDenied),
			reason:   HostFailureReasonTokenMint,
			terminal: true,
			cause:    err,
		}
	}
	var configErr *app.ConfigError
	if errors.As(err, &configErr) {
		return extensionFailure{
			class:    string(sdk.FailureAuthDenied),
			reason:   HostFailureReasonTokenMint,
			terminal: true,
			cause:    err,
		}
	}
	return extensionFailure{
		class:    string(sdk.FailureAuthDenied),
		reason:   HostFailureReasonTokenMint,
		terminal: true,
		cause:    errors.New("github app token mint denied"),
	}
}
