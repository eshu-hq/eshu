// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import "testing"

func writeTreeSitterRichFixtures(t *testing.T, repoDir string) {
	t.Helper()
	writeTreeSitterWebAndScriptingFixtures(t, repoDir)
	writeTreeSitterSystemsAndMobileFixtures(t, repoDir)
}

func writeTreeSitterWebAndScriptingFixtures(t *testing.T, repoDir string) {
	t.Helper()

	writeTestFile(t, repoDir, "web/utils.ts", `export type Price = number;

export interface Formatter {
  format(n: Price): string;
}

export function formatPrice(
  amount: Price,
  currency: string
): string {
  function padZero(v: number): string {
    return String(v);
  }
  return currency + padZero(amount);
}

export const formatArrow = (
  val: number,
  prefix: string
): string => {
  return formatPrice(val, prefix);
};
`)
	writeTestFile(t, repoDir, "web/index.ts", `export { formatPrice } from './utils';
export * from './component';
`)
	writeTestFile(t, repoDir, "web/component.tsx", `import { formatPrice } from './utils';

export class BaseWidget {}

@Component("price")
export class PriceWidget extends BaseWidget {
  @memoize
  render(
    value: number,
    label: string
  ) {
    const text = formatPrice(value, label);
    return <div className="price">{text}</div>;
  }
}
`)
	writeTestFile(t, repoDir, "web/legacy.js", `const { formatPrice } = require('./utils');

export class BasePrinter {}

export class LegacyPrinter extends BasePrinter {
  printAll(items) {
    function innerFormat(x) {
      return formatPrice(x, "$");
    }
    return innerFormat(items[0]);
  }
}
`)
	writeTestFile(t, repoDir, "ml/helpers.py", "def normalize_score(\n    raw: float,\n    scale: float\n) -> float:\n    return raw * scale\n\ndef with_default_dict(x={}):\r\n    return x\r\n\ndef inline_default_dict(x={}): return x\n")
	writeTestFile(t, repoDir, "ml/predictor.py", `from helpers import normalize_score

class BaseModel:
    pass

class Predictor(BaseModel):
    class Config:
        pass

    @app.route("/predict")
    def predict(
        self,
        raw: float
    ) -> float:
        def inner_adjust(v: float) -> float:
            return normalize_score(v, 2.0)
        return inner_adjust(raw)
`)
	writeTestFile(t, repoDir, "scripts/worker.rb", `require_relative 'base'

class Worker < BaseWorker
  def perform(
    item,
    opts
  )
    step_one()
  end

  def step_one
    1
  end
end
`)
	writeTestFile(t, repoDir, "php/Handler.php", `<?php
use App\Core\BaseHandler;

#[Route("/items")]
class Handler extends BaseHandler {
    public function handle(
        string $id,
        int $limit
    ) {
        process_item($id);
    }
}

function process_item(string $id) {}
`)
}

func writeTreeSitterSystemsAndMobileFixtures(t *testing.T, repoDir string) {
	t.Helper()

	writeTestFile(t, repoDir, "native/engine.rs", `pub trait Runner {
    fn start(&self);
}

pub struct Engine;

impl Runner for Engine {
    pub fn start(
        &self,
    ) {
        fn inner_boot() {
            boot_engine();
        }
        inner_boot();
    }
}

pub fn boot_engine() {}

#[test]
fn test_engine_boot() {
    boot_engine();
}
`)
	writeTestFile(t, repoDir, "native/lib.rs", `pub use crate::engine::boot_engine;
`)
	writeTestFile(t, repoDir, "jvm/App.java", `import com.example.BaseApp;

public class App extends BaseApp {
    @GetMapping("/run")
    public void execute(
        String input,
        int retries
    ) {
        runTask();
    }

    @Test
    public void verifyExecute() {
        execute("a", 1);
    }

    private void runTask() {}
}
`)
	writeTestFile(t, repoDir, "csrc/math.c", `#include "math.h"

struct Vec2 {
    int x;
    int y;
};

typedef int Scalar;

static int helper_add(int a, int b) {
    return a + b;
}

int compute_sum(
    int a,
    int b
) {
    return helper_add(a, b);
}
`)
	writeTestFile(t, repoDir, "cpp/calc.cpp", `#include <vector>

class BaseCalc {};

class Calc : public BaseCalc {
public:
    int compute(
        int a,
        int b
    ) {
        return add_vals(a, b);
    }
};

int add_vals(int a, int b) {
    return a + b;
}
`)
	writeTestFile(t, repoDir, "dotnet/Svc.cs", `using System.Threading.Tasks;

public class BaseSvc {}

public class Svc : BaseSvc {
    [Fact]
    public void Run(
        string arg
    ) {
        void LocalStep() {
            DoWork();
        }
        LocalStep();
    }

    public void RunExpress() => DoWork();

    private void DoWork() {}
}
`)
	writeTestFile(t, repoDir, "kt/Service.kt", `import com.example.BaseService

class KtService : BaseService() {
    @Route("/launch")
    fun launch(
        name: String,
        count: Int
    ) {
        fun innerLaunch() {
            ktHelper()
        }
        innerLaunch()
    }

    private fun ktHelper() {}
}
`)
	writeTestFile(t, repoDir, "ios/App.swift", `import Foundation

protocol Runnable {
    func startApp()
}

@MainActor
class SwiftApp: Runnable {
    func startApp(
        mode: String
    ) {
        func innerStart() {
            swiftHelper()
        }
        innerStart()
    }

    private func swiftHelper() {}
}
`)
	writeTestFile(t, repoDir, "pkg/core.go", `package pkg
func GoEntry() {}
`)
}
