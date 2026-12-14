// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scopedtoken

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CompositeResolver tries scoped-token resolvers in order and returns the first
// match. Unknown credentials fall through; resolver errors fail closed.
type CompositeResolver struct {
	resolvers []auth.ScopedTokenResolver
}

// ChainResolvers returns one resolver that tries each non-nil resolver in
// order. It returns nil when no resolver is configured.
func ChainResolvers(resolvers ...auth.ScopedTokenResolver) auth.ScopedTokenResolver {
	chain := make([]auth.ScopedTokenResolver, 0, len(resolvers))
	for _, resolver := range resolvers {
		if resolver != nil {
			chain = append(chain, resolver)
		}
	}
	if len(chain) == 0 {
		return nil
	}
	return &CompositeResolver{resolvers: chain}
}

// ResolveScopedToken implements auth.ScopedTokenResolver.
func (r *CompositeResolver) ResolveScopedToken(
	ctx context.Context,
	credential string,
) (auth.AuthContext, bool, error) {
	if r == nil {
		return auth.AuthContext{}, false, nil
	}
	for _, resolver := range r.resolvers {
		auth, ok, err := resolver.ResolveScopedToken(ctx, credential)
		if err != nil || ok {
			return auth, ok, err
		}
	}
	return auth.AuthContext{}, false, nil
}

// PostgresIdentityResolver resolves generated personal and service-principal
// API tokens from identity_token_metadata and active identity role grants.
type PostgresIdentityResolver struct {
	store       *pgstatus.ScopedAPITokenStore
	now         func() time.Time
	logger      *slog.Logger
	instruments *telemetry.Instruments
}

// NewPostgresIdentityResolver constructs a resolver for generated
// identity-backed API tokens.
func NewPostgresIdentityResolver(store *pgstatus.ScopedAPITokenStore) *PostgresIdentityResolver {
	return &PostgresIdentityResolver{store: store, now: time.Now}
}

// ResolveScopedToken implements auth.ScopedTokenResolver.
func (r *PostgresIdentityResolver) ResolveScopedToken(
	ctx context.Context,
	credential string,
) (auth.AuthContext, bool, error) {
	if r == nil || r.store == nil {
		return auth.AuthContext{}, false, nil
	}
	credential = trimCredential(credential)
	if credential == "" {
		return auth.AuthContext{}, false, nil
	}
	now := r.now()
	if now.IsZero() {
		now = time.Now()
	}
	tokenHash := pgstatus.ScopedAPITokenHash(credential)
	resolution, ok, err := r.store.ResolveIdentityAPITokenHash(ctx, tokenHash, now)
	if err != nil || !ok {
		return auth.AuthContext{}, ok, r.classifyStoreError(ctx, err)
	}
	if err := r.store.MarkIdentityAPITokenUsed(ctx, tokenHash, now); err != nil {
		return auth.AuthContext{}, false, r.classifyStoreError(ctx, err)
	}
	return auth.AuthContext{
		Mode:                         auth.AuthModeScoped,
		TenantID:                     resolution.TenantID,
		WorkspaceID:                  resolution.WorkspaceID,
		SubjectClass:                 resolution.SubjectClass,
		SubjectIDHash:                resolution.SubjectIDHash,
		PolicyRevisionHash:           resolution.PolicyRevisionHash,
		RoleIDs:                      append([]string(nil), resolution.RoleIDs...),
		PermissionCatalogEnforced:    true,
		AllowedPermissionFeatures:    append([]string(nil), resolution.AllowedPermissionFeatures...),
		AllowedPermissionDataClasses: append([]string(nil), resolution.AllowedPermissionDataClasses...),
		AllowedScopeIDs:              append([]string(nil), resolution.AllowedScopeIDs...),
		AllowedRepositoryIDs:         append([]string(nil), resolution.AllowedRepositoryIDs...),
		AllScopes:                    resolution.AllScopes,
	}, true, nil
}

func trimCredential(credential string) string {
	return strings.TrimSpace(credential)
}

// WithTelemetry attaches the logger and instruments the resolver reports an
// identity-store outage on (#7586) and returns the resolver for chaining. A nil
// logger falls back to slog.Default, as the Postgres pool does; nil instruments
// skip the counter. Call it during wiring, before the resolver serves requests.
func (r *PostgresIdentityResolver) WithTelemetry(
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) *PostgresIdentityResolver {
	if r == nil {
		return nil
	}
	r.logger = logger
	r.instruments = instruments
	return r
}

// classifyStoreError marks a transient identity-store failure with
// querycontract.ErrIdentityStoreUnavailable so the auth middleware answers a
// retryable 503 instead of a flat 401 (#7586), and reports it once per request
// on the log and counter an operator reads. Every other error, including a
// rejected statement or a caller cancel, is returned unchanged: it is not an
// outage and keeps the middleware's bare 401. The driver cause stays reachable
// through errors.Is and errors.As. It returns nil for nil.
func (r *PostgresIdentityResolver) classifyStoreError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	class, ok := identityStoreOutageClass(err)
	if !ok {
		return err
	}
	logger := r.logger
	if logger == nil {
		logger = slog.Default()
	}
	// A topology refusal does not clear on its own, so it logs at error level;
	// unavailable and timeout are blips that usually clear in seconds.
	level := slog.LevelWarn
	if class == identityStoreClassTopology {
		level = slog.LevelError
	}
	logger.Log(ctx, level, "identity store unavailable; credential not evaluated, answering retryable 503",
		telemetry.EventAttr(telemetry.EventAuthIdentityStoreUnavailable),
		slog.String(telemetry.LogKeyFailureClass, class),
	)
	if r.instruments != nil && r.instruments.AuthIdentityStoreUnavailable != nil {
		r.instruments.AuthIdentityStoreUnavailable.Add(ctx, 1,
			metric.WithAttributes(attribute.String(telemetry.MetricDimensionFailureClass, class)))
	}
	return fmt.Errorf("%w: %w", querycontract.ErrIdentityStoreUnavailable, err)
}

// identityStoreClassTopology is the failure_class for a writer refused because
// its role, system, database, or primary history differs from the bootstrapped
// one. The other two classes are boundederr kinds (unavailable, timeout).
const identityStoreClassTopology = "topology"

// identityStoreOutageClass reports whether err means the identity store could
// not be reached and, if so, its closed failure class: unavailable or timeout
// (transient) or topology (permanent until restart). It reads the shared
// topology sentinel, a resource-limit SQLSTATE (class 53), the bounded Postgres
// error's Kind, the two database/sql connection sentinels, and (for unbounded
// pools such as external coreserve callers) the equivalent driver/network
// outage classification from boundederr.Wrap (covering bare *pgconn.ConnectError,
// net.Error, timeouts, and transient SQLSTATEs); it never reads error text. A
// caller cancel and a failed statement are not outages.
func identityStoreOutageClass(err error) (string, bool) {
	// A writer refused for a topology mismatch reaches here as a connect error,
	// which boundederr classes as unavailable. It is permanent until restart, so
	// it gets its own class ahead of the Kind switch: "unavailable" would tell an
	// operator to retry shortly forever.
	if errors.Is(err, db.ErrWrongTopology) {
		return identityStoreClassTopology, true
	}
	// PostgreSQL refusing work for lack of resources (SQLSTATE class 53: too many
	// connections, out of memory, disk full) is the connection-limit blip the
	// issue names. boundederr classes a server error as failed, because it checks
	// a PgError before a connect error, so the class is read here from the code.
	var serverErr *pgconn.PgError
	if errors.As(err, &serverErr) && strings.HasPrefix(serverErr.Code, "53") {
		return string(boundederr.KindUnavailable), true
	}
	var bounded *boundederr.Error
	if errors.As(err, &bounded) {
		if kind := bounded.Kind(); kind == boundederr.KindUnavailable || kind == boundederr.KindTimeout {
			return string(kind), true
		}
		return "", false
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return string(boundederr.KindUnavailable), true
	}
	// Unbounded pools (e.g. stdlib.OpenDB passed by an external coreserve
	// consumer) surface bare *pgconn.ConnectError, net.Error, context deadlines,
	// or transient SQLSTATEs directly without *boundederr.Error wrapping (#11802).
	if wrapped, ok := boundederr.Wrap(err).(*boundederr.Error); ok {
		if kind := wrapped.Kind(); kind == boundederr.KindUnavailable || kind == boundederr.KindTimeout {
			return string(kind), true
		}
	}
	return "", false
}
