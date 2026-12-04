# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""The package import graph at the head under audit, and the depguard rules.

Repository packages are named by their repo-relative directory. Other imports
are named ``ext:<import path>`` or ``std:<import path>``.
"""

from __future__ import annotations

import json
import os
import re
import subprocess

_FIELDS = "ImportPath,Dir,Imports,TestImports,XTestImports,IgnoredGoFiles,Error"
_MODULE_RE = re.compile(r"^(go|sdk)/(.+/)?go\.mod$")
_IMPORT_DECL_RE = re.compile(r'^import\s+(?:[\w.]+\s+)?"([^"]+)"|^import\s*\(\n(.*?)^\)', re.M | re.S)


class Graph:
    """Imports per package directory: production, same-package tests (test),
    and external test packages (xtest)."""

    def __init__(self, root: str, production: dict[str, set[str]], test: dict[str, set[str]],
                 module_paths: dict[str, str], xtest: dict[str, set[str]] | None = None) -> None:
        self.root = root
        self.production = production
        self.test = test
        self.module_paths = module_paths
        self.xtest = xtest or {}
        self._closure: dict[str, set[str]] = {}

    def closure(self, package: str) -> set[str]:
        """Returns every import package reaches through production imports."""
        if package not in self._closure:
            seen: set[str] = set()
            stack = [package]
            while stack:
                for dep in self.production.get(stack.pop(), ()):
                    if dep not in seen:
                        seen.add(dep)
                        stack.append(dep)
            self._closure[package] = seen
        return self._closure[package]

    def import_path(self, target: str) -> str:
        """Returns the Go import path of a graph target."""
        if target.startswith(("ext:", "std:")):
            return target[4:]
        for directory, module in sorted(self.module_paths.items(), key=lambda kv: -len(kv[0])):
            if target == directory or target.startswith(directory + "/"):
                return module + target[len(directory):]
        return target

    def locate(self, package: str, target: str, tests: bool = False) -> str:
        """Returns file:line of the import of target by package."""
        needle = f'"{self.import_path(target)}"'
        directory = os.path.join(self.root, package)
        for name in sorted(os.listdir(directory)) if os.path.isdir(directory) else []:
            if not name.endswith(".go") or name.endswith("_test.go") != tests:
                continue
            with open(os.path.join(directory, name), encoding="utf-8") as handle:
                for number, line in enumerate(handle, 1):
                    if needle in line:
                        return f"{package}/{name}:{number}"
        return f"{package} (import is transitive)"


def load_json(root: str, path: str) -> Graph:
    """Returns the graph described by a fixture file, for tests."""
    with open(path, encoding="utf-8") as handle:
        data = json.load(handle)
    return Graph(root, {k: set(v.get("imports", [])) for k, v in data.items()},
                 {k: set(v.get("test", [])) for k, v in data.items()}, {},
                 {k: set(v.get("xtest", [])) for k, v in data.items()})


def load_go(root: str) -> Graph:
    """Returns the graph of every Go module under go/ and sdk/ in root.

    Raises:
        RuntimeError: go list failed or reported a package it could not load,
            because a partial graph would hide violations.
    """
    tracked = subprocess.run(["git", "ls-files"], cwd=root, capture_output=True, check=True, text=True)
    modules = sorted(os.path.dirname(p) for p in tracked.stdout.splitlines()
                     if _MODULE_RE.match(p) and "/testdata/" not in p)
    module_paths = {}
    for directory in modules:
        with open(os.path.join(root, directory, "go.mod"), encoding="utf-8") as handle:
            module_paths[directory] = re.search(r"^module\s+(\S+)", handle.read(), re.M).group(1)
    records = []
    for directory in modules:
        records.extend(_go_list(os.path.join(root, directory)))
    local = {r["ImportPath"]: os.path.relpath(r["Dir"], os.path.realpath(root)) for r in records}

    def name(imported: str) -> str:
        if imported in local:
            return local[imported]
        return ("ext:" if "." in imported.split("/")[0] else "std:") + imported

    production: dict[str, set[str]] = {}
    test: dict[str, set[str]] = {}
    xtest: dict[str, set[str]] = {}
    for record in records:
        package = local[record["ImportPath"]]
        prod = {name(i) for i in record.get("Imports") or []}
        tests = {name(i) for i in record.get("TestImports") or []}
        external = {name(i) for i in record.get("XTestImports") or []}
        # Build-tag gated files are invisible to Imports; read them directly.
        for filename in record.get("IgnoredGoFiles") or []:
            path = os.path.join(record["Dir"], filename)
            into = prod
            if filename.endswith("_test.go"):
                into = external if package_name(path).endswith("_test") else tests
            into.update(name(i) for i in file_imports(path))
        production[package] = prod
        test[package] = tests
        xtest[package] = external
    return Graph(root, production, test, module_paths, xtest)


def _go_list(directory: str) -> list[dict]:
    env = {k: v for k, v in os.environ.items() if k != "GOROOT"}
    env["GOWORK"] = "off"
    proc = subprocess.run(["go", "list", "-e", f"-json={_FIELDS}", "./..."], cwd=directory,
                          capture_output=True, text=True, env=env, check=False, timeout=600)
    if proc.returncode != 0:
        raise RuntimeError(f"go list in {directory}: {proc.stderr.strip()}")
    decoder, text, offset, records = json.JSONDecoder(), proc.stdout, 0, []
    while offset < len(text):
        if text[offset].isspace():
            offset += 1
            continue
        record, offset = decoder.raw_decode(text, offset)
        error = (record.get("Error") or {}).get("Err", "")
        if error and "build constraints exclude all Go files" not in error:
            raise RuntimeError(f"go list {record.get('ImportPath')}: {error}")
        records.append(record)
    return records


def package_name(path: str) -> str:
    """Returns the package clause of a Go file."""
    with open(path, encoding="utf-8") as handle:
        match = re.search(r"^package\s+(\w+)", handle.read(), re.M)
    return match.group(1) if match else ""


def file_imports(path: str) -> list[str]:
    """Returns the import paths of a Go file, whatever its build tags."""
    with open(path, encoding="utf-8") as handle:
        source = re.sub(r"//[^\n]*", "", handle.read())
    found: list[str] = []
    for single, group in _IMPORT_DECL_RE.findall(source):
        found.extend([single] if single else re.findall(r'"([^"]+)"', group))
    return found


def depguard_rules(root: str) -> dict[str, dict[str, list[str]]]:
    """Returns rule name to its files globs and denied packages."""
    rules: dict[str, dict[str, list[str]]] = {}
    inside, current = False, None
    with open(os.path.join(root, "go/.golangci.yml"), encoding="utf-8") as handle:
        for line in handle:
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(line) - len(line.lstrip(" "))
            if indent == 6 and stripped == "rules:":
                inside = True
            elif inside and indent <= 6:
                inside = False
            elif inside and indent == 8:
                current = rules.setdefault(stripped.rstrip(":"), {"files": [], "deny": []})
            elif inside and stripped.startswith('- "'):
                current["files"].append(stripped[3:].rstrip('"'))
            elif inside and stripped.startswith("- pkg:"):
                current["deny"].append(stripped.split(":", 1)[1].strip())
    return rules


def glob_regex(glob: str) -> re.Pattern[str]:
    """Returns the regex of a depguard files glob."""
    pattern = re.escape(glob).replace(r"\*\*/", "(.*/)?").replace(r"\*\*", ".*").replace(r"\*", "[^/]*")
    return re.compile("^" + pattern + "$")
