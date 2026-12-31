// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

func TestRunInstallsSignalContextBeforeObservedServiceStartup(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	runPath := filepath.Join(filepath.Dir(filename), "run.go")
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, runPath, nil, 0)
	if err != nil {
		t.Fatalf("parse run.go: %v", err)
	}

	var runDecl *ast.FuncDecl
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "Run" {
			runDecl = fn
			break
		}
	}
	if runDecl == nil || runDecl.Body == nil {
		t.Fatal("func Run not found in run.go")
	}

	var (
		signalPos   token.Pos
		signalCtx   string
		signalStop  string
		deferStopAt token.Pos
		buildPos    token.Pos
		buildCtxArg string
		lockCtxArgs = map[string]string{}
	)

	ast.Inspect(runDecl.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.AssignStmt:
			if len(node.Lhs) == 2 && len(node.Rhs) == 1 {
				if call, ok := node.Rhs[0].(*ast.CallExpr); ok && callName(call) == "signal.NotifyContext" {
					signalPos = node.Pos()
					if id, ok := node.Lhs[0].(*ast.Ident); ok {
						signalCtx = id.Name
					}
					if id, ok := node.Lhs[1].(*ast.Ident); ok {
						signalStop = id.Name
					}
				}
			}
		case *ast.DeferStmt:
			if signalStop != "" && deferStopAt == token.NoPos {
				if id, ok := node.Call.Fun.(*ast.Ident); ok && id.Name == signalStop {
					deferStopAt = node.Pos()
				}
			}
		case *ast.CallExpr:
			name := callName(node)
			switch name {
			case "buildObservedReducerService":
				buildPos = node.Pos()
				if len(node.Args) > 0 {
					if id, ok := node.Args[0].(*ast.Ident); ok {
						buildCtxArg = id.Name
					}
				}
			case "maintenance.OpenArgoCDScopeIndexLockPool", "openSecretLinesLockPool", "maintenance.OpenIaCReachabilityLockPool":
				if len(node.Args) > 0 {
					if id, ok := node.Args[0].(*ast.Ident); ok {
						lockCtxArgs[name] = id.Name
					}
				}
			}
		}
		return true
	})

	if signalPos == token.NoPos || signalCtx == "" || signalStop == "" {
		t.Fatal("Run must install signal.NotifyContext(parent, ...)")
	}
	if buildPos == token.NoPos {
		t.Fatal("Run must call buildObservedReducerService")
	}
	if signalPos >= buildPos {
		t.Fatalf("signal.NotifyContext (line %d) must precede buildObservedReducerService (line %d) so startup ledger seeding receives SIGINT/SIGTERM cancellation",
			fset.Position(signalPos).Line, fset.Position(buildPos).Line)
	}
	if deferStopAt == token.NoPos || deferStopAt < signalPos || deferStopAt > buildPos {
		t.Fatalf("Run must register defer %s() between signal.NotifyContext (line %d) and buildObservedReducerService (line %d), got line %d",
			signalStop, fset.Position(signalPos).Line, fset.Position(buildPos).Line, fset.Position(deferStopAt).Line)
	}
	if buildCtxArg != signalCtx {
		t.Fatalf("buildObservedReducerService first arg = %q, want signal context %q", buildCtxArg, signalCtx)
	}
	for _, fnName := range []string{
		"maintenance.OpenArgoCDScopeIndexLockPool",
		"openSecretLinesLockPool",
		"maintenance.OpenIaCReachabilityLockPool",
	} {
		if got := lockCtxArgs[fnName]; got != signalCtx {
			t.Fatalf("%s first arg = %q, want signal context %q", fnName, got, signalCtx)
		}
	}
}

func callName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		if pkg, ok := fn.X.(*ast.Ident); ok {
			return pkg.Name + "." + fn.Sel.Name
		}
	}
	return ""
}

type blockingSeedGraphReader struct {
	stubCypherReader
	enteredOnce sync.Once
	entered     chan struct{}
}

func (r *blockingSeedGraphReader) Run(ctx context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	r.enteredOnce.Do(func() { close(r.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBuildObservedReducerServiceAbortsPromptlyOnStartupSignalCancel(t *testing.T) {
	t.Parallel()

	rawDB := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = rawDB.Close() })

	meter := noopmetric.NewMeterProvider().Meter("startup-signal-cancel")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}

	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	sigCtx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

	reader := &blockingSeedGraphReader{entered: make(chan struct{})}
	errCh := make(chan error, 1)
	go func() {
		_, _, _, _, buildErr := buildObservedReducerService(
			sigCtx,
			rawDB,
			stubGraphExecutor{},
			stubCypherExecutor{},
			stubCypherReader{},
			reader,
			func(name string) string {
				if name == "ESHU_GRAPH_BACKEND" {
					return string(runtimecfg.GraphBackendNeo4j)
				}
				if name == activationObligationConsumerEnabledEnv || name == producerActivationConsumerEnabledEnv || name == repositoryRetirementRunnerEnabledEnv {
					return "false"
				}
				return ""
			},
			nooptrace.NewTracerProvider().Tracer("startup-signal-cancel"),
			instruments,
			meter,
			logger,
			nil,
		)
		errCh <- buildErr
	}()

	select {
	case <-reader.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SeedProjectedSourceLedgers to reach graphReader.Run")
	}

	// Cancel the signal context while SeedProjectedSourceLedgers is blocked.
	cancelParent()

	var buildErr error
	select {
	case buildErr = <-errCh:
	case <-time.After(5 * time.Second):
		t.Fatal("buildObservedReducerService hung after startup signal context cancellation")
	}
	if !errors.Is(buildErr, context.Canceled) {
		t.Fatalf("buildObservedReducerService() error = %v, want context.Canceled", buildErr)
	}
	if !strings.Contains(buildErr.Error(), "code interproc projected edge backfill") {
		t.Fatalf("buildObservedReducerService() error = %q, want substring %q", buildErr.Error(), "code interproc projected edge backfill")
	}

	logBuf.Reset()
	if handled := handleReducerStartupError(sigCtx, logger, "build_observed_service", buildErr); handled != nil {
		t.Fatalf("handleReducerStartupError(canceled startup) = %v, want nil", handled)
	}
	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &record); err != nil {
		t.Fatalf("unmarshal startup cancel log %q: %v", logBuf.String(), err)
	}
	if got := record["event_name"]; got != "reducer.startup_canceled" {
		t.Fatalf("log event_name = %v, want reducer.startup_canceled", got)
	}
	if got := record["stage"]; got != "build_observed_service" {
		t.Fatalf("log stage = %v, want build_observed_service", got)
	}
}

func TestHandleReducerStartupError(t *testing.T) {
	t.Parallel()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	deadlineCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()

	wrappedCancel := fmt.Errorf("code interproc projected edge backfill: %w", context.Canceled)
	wrappedDeadline := fmt.Errorf("code interproc projected edge backfill: %w", context.DeadlineExceeded)
	startupBoom := errors.New("postgres unreachable")

	cases := []struct {
		name      string
		ctx       context.Context
		err       error
		wantErr   error
		wantEvent bool
	}{
		{
			name:    "nil error returns nil without logging",
			ctx:     canceledCtx,
			err:     nil,
			wantErr: nil,
		},
		{
			name:      "canceled startup context with wrapped context.Canceled returns nil and logs event",
			ctx:       canceledCtx,
			err:       wrappedCancel,
			wantErr:   nil,
			wantEvent: true,
		},
		{
			name:    "live context with downstream context.Canceled preserves error",
			ctx:     context.Background(),
			err:     wrappedCancel,
			wantErr: wrappedCancel,
		},
		{
			name:    "deadline exceeded context preserves timeout error",
			ctx:     deadlineCtx,
			err:     wrappedDeadline,
			wantErr: wrappedDeadline,
		},
		{
			name:    "canceled context with non-cancel error preserves error",
			ctx:     canceledCtx,
			err:     startupBoom,
			wantErr: startupBoom,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))
			got := handleReducerStartupError(tc.ctx, logger, "build_observed_service", tc.err)
			if !errors.Is(got, tc.wantErr) || (tc.wantErr == nil && got != nil) {
				t.Fatalf("handleReducerStartupError() = %v, want %v", got, tc.wantErr)
			}
			hasLog := strings.Contains(buf.String(), "reducer.startup_canceled")
			if hasLog != tc.wantEvent {
				t.Fatalf("startup_canceled logged = %v (buf=%q), want %v", hasLog, buf.String(), tc.wantEvent)
			}
		})
	}
}
