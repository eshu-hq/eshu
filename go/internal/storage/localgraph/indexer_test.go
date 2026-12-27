// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitignorePrunedDirsAndMaxFileBytes(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, ".gitignore", "ignored_dir/\n*.gen.go\n")
	writeTestFile(t, repoDir, "keep.go", "package keep\nfunc Keep() {}\n")
	writeTestFile(t, repoDir, "skip.gen.go", "package keep\nfunc SkipGen() {}\n")
	writeTestFile(t, repoDir, "ignored_dir/a.go", "package ign\nfunc Ign() {}\n")
	writeTestFile(t, repoDir, "node_modules/pkg/index.js", "export function nm() {}\n")
	writeTestFile(t, repoDir, "vendor/lib/lib.go", "package lib\nfunc Vend() {}\n")
	writeTestFile(t, repoDir, "big.go", "package keep\n// "+strings.Repeat("x", 4096)+"\nfunc Big() {}\n")

	store, err := Open(ctx, filepath.Join(t.TempDir(), "filter.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, IndexOptions{
		WorktreeRoot: repoDir,
		MaxFileBytes: 1024,
	})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	if stats.FilesIndexed != 1 {
		t.Fatalf("expected only keep.go indexed, got %d", stats.FilesIndexed)
	}
	syms, err := testFindSymbols(ctx, store, "", "")
	if err != nil || len(syms) != 1 || syms[0].Name != "Keep" {
		t.Fatalf("expected only Keep symbol, got syms=%+v err=%v", syms, err)
	}
}

func TestMultiLanguageExtractionGoTSPythonAndOthers(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "go/svc.go", `package svc
type Base struct{}
type Service struct {
	Base
}
func (s *Service) Handle() { s.helper() }
func (s *Service) helper() {}
`)
	writeTestFile(t, repoDir, "web/utils.ts", `export function formatPrice(n: number): string {
  return String(n);
}
export class BaseWidget {}
export class PriceWidget extends BaseWidget {
  render() {
    return formatPrice(10);
  }
}
`)
	writeTestFile(t, repoDir, "web/app.ts", `import { formatPrice } from './utils';
export function renderApp() {
  return formatPrice(99);
}
`)
	writeTestFile(t, repoDir, "ml/core.py", `class BaseModel:
    pass

class Predictor(BaseModel):
    @app.route("/predict")
    def predict(self):
        return helper_score()

def helper_score():
    return 1.0
`)
	writeTestFile(t, repoDir, "native/lib.rs", `pub trait Runner {}
pub struct Engine;
impl Runner for Engine {
    pub fn start(&self) {
        boot_engine();
    }
}
pub fn boot_engine() {}
`)
	writeTestFile(t, repoDir, "jvm/App.java", `public class App extends BaseApp {
    public void execute() {
        runTask();
    }
    private void runTask() {}
}
`)
	writeTestFile(t, repoDir, "scripts/worker.rb", `class Worker < BaseWorker
  def perform
    step_one()
  end
  def step_one
    1
  end
end
`)
	writeTestFile(t, repoDir, "php/Handler.php", `<?php
class Handler extends BaseHandler {
    public function handle() {
        process_item();
    }
}
function process_item() {}
`)
	writeTestFile(t, repoDir, "native/calc.cpp", `class Calc {
public:
    int compute() {
        return add_vals();
    }
};
int add_vals() { return 1; }
`)
	writeTestFile(t, repoDir, "dotnet/Svc.cs", `public class Svc {
    public void Run() {
        DoWork();
    }
    private void DoWork() {}
}
`)
	writeTestFile(t, repoDir, "kt/Service.kt", `class KtService {
    fun launch() {
        ktHelper()
    }
    fun ktHelper() {}
}
`)
	writeTestFile(t, repoDir, "ios/App.swift", `class SwiftApp {
    func startApp() {
        swiftHelper()
    }
    func swiftHelper() {}
}
`)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "multi.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	stats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	if stats.FilesIndexed != 12 {
		t.Fatalf("expected 12 files indexed, got %d", stats.FilesIndexed)
	}

	// TS import_binding: renderApp -> formatPrice.
	fpRecs, err := testFindSymbols(ctx, store, "formatPrice", "typescript")
	if err != nil || len(fpRecs) != 1 {
		t.Fatalf("expected formatPrice symbol, got %+v err=%v", fpRecs, err)
	}
	fpCallers, err := testGetCallers(ctx, store, fpRecs[0].UID, 2)
	if err != nil || len(fpCallers) < 2 {
		t.Fatalf("expected >=2 callers for formatPrice (render + renderApp), got hits=%+v err=%v", fpCallers, err)
	}

	// Python same_file call: predict -> helper_score.
	hsRecs, err := testFindSymbols(ctx, store, "helper_score", "python")
	if err != nil || len(hsRecs) != 1 {
		t.Fatalf("expected helper_score symbol, got %+v err=%v", hsRecs, err)
	}
	hsCallers, err := testGetCallers(ctx, store, hsRecs[0].UID, 2)
	if err != nil || len(hsCallers) != 1 || hsCallers[0].Symbol.Name != "predict" {
		t.Fatalf("expected predict to call helper_score, got hits=%+v err=%v", hsCallers, err)
	}

	// Rust method call: start -> boot_engine.
	beRecs, err := testFindSymbols(ctx, store, "boot_engine", "rust")
	if err != nil || len(beRecs) != 1 {
		t.Fatalf("expected boot_engine symbol, got %+v err=%v", beRecs, err)
	}
	beCallers, err := testGetCallers(ctx, store, beRecs[0].UID, 2)
	if err != nil || len(beCallers) != 1 || beCallers[0].Symbol.Name != "start" {
		t.Fatalf("expected start to call boot_engine, got hits=%+v err=%v", beCallers, err)
	}

	// Java method call: execute -> runTask.
	rtRecs, err := testFindSymbols(ctx, store, "runTask", "java")
	if err != nil || len(rtRecs) != 1 {
		t.Fatalf("expected runTask symbol, got %+v err=%v", rtRecs, err)
	}
	rtCallers, err := testGetCallers(ctx, store, rtRecs[0].UID, 2)
	if err != nil || len(rtCallers) != 1 || rtCallers[0].Symbol.Name != "execute" {
		t.Fatalf("expected execute to call runTask, got hits=%+v err=%v", rtCallers, err)
	}
}
