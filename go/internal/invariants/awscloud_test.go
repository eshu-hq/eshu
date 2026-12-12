// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/ast"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	awsServiceTree    = "go/internal/collector/awscloud/service/"
	awsCloudTree      = "go/internal/collector/awscloud/..."
	awsSDKServicePkg  = "ext:github.com/aws/aws-sdk-go-v2/service/..."
	awsSDKConfigPkg   = "ext:github.com/aws/aws-sdk-go-v2/config"
	awsSDKSTSCredsPkg = "ext:github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	cmdTree           = "go/cmd/..."
)

// minCmdPackages guards against go/cmd moving and the command-closure check
// seeing nothing (#12597).
const minCmdPackages = 40

// minScanners guards against the tree moving and the check seeing nothing. It
// is the count the scoped SDK rule covered when it was removed.
const minScanners = 119

// writeSide lists the trees that own graph writes, reducer logic, and query
// behavior. AWS service packages emit facts and must not reach them. The
// depguard rule collector-no-query also denies query, but only where lint runs.
var writeSide = []string{
	"go/internal/storage/...",
	"go/internal/reducer/...",
	"go/internal/projector/...",
	"go/internal/graph/...",
	"go/internal/workflow/...",
	"go/internal/query/...",
}

// writeSideImports returns the imports of the AWS service packages and their
// tests that fall under a write-side tree.
func (r *repository) writeSideImports() []string {
	var found []string
	for dir, pkg := range r.packages {
		if !strings.HasPrefix(dir, awsServiceTree) {
			continue
		}
		for _, imports := range []map[string]string{pkg.prod, pkg.test, pkg.xtest} {
			for imported, where := range imports {
				if slices.ContainsFunc(writeSide, func(tree string) bool { return matches(imported, tree) }) {
					found = append(found, fmt.Sprintf("%s imports %s", where, imported))
				}
			}
		}
	}
	slices.Sort(found)
	return found
}

// serviceBoundaryImports applies two per-service import rules to every AWS
// service, including services added after the scoped rules were removed: a
// runtimebind package imports no other service, and a scanner package does not
// import the AWS SDK. TestImportBans covers only the services the ledger lists.
func (r *repository) serviceBoundaryImports() []string {
	var found []string
	for dir, pkg := range r.packages {
		rest, ok := strings.CutPrefix(dir, awsServiceTree)
		if !ok {
			continue
		}
		service, below, nested := strings.Cut(rest, "/")
		for imported, where := range pkg.prod {
			if !nested && matches(imported, "ext:github.com/aws/aws-sdk-go-v2") {
				found = append(found, fmt.Sprintf("%s imports %s, the AWS SDK", where, imported))
			}
			if path.Base(below) == "runtimebind" && matches(imported, awsServiceTree+"...") &&
				!matches(imported, awsServiceTree+service+"/...") {
				found = append(found, fmt.Sprintf("%s imports %s, another service", where, imported))
			}
		}
	}
	slices.Sort(found)
	return found
}

// initShape checks that a runtimebind package registers its scanner from one
// init function and does nothing else while the package loads: one init, one
// statement, no call outside a function literal, no side-effect import.
func initShape(root, dir string) ([]string, error) {
	files, err := goFiles(root, dir, false)
	if err != nil {
		return nil, err
	}
	var found []string
	inits, registers := 0, 0
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, spec := range file.ast.Imports {
			if spec.Name != nil && spec.Name.Name == "_" {
				value, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", file.name, err)
				}
				found = append(found, fmt.Sprintf("%s imports %s for its side effects", file.at(spec), value))
			}
		}
		ast.Inspect(file.ast, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && callName(call) == "awsruntime.Register" {
				registers++
			}
			return true
		})
		for _, decl := range file.ast.Decls {
			switch decl := decl.(type) {
			case *ast.GenDecl:
				found = append(found, loadTimeCalls(file, decl)...)
			case *ast.FuncDecl:
				if decl.Recv != nil || decl.Name.Name != "init" {
					continue
				}
				inits++
				found = append(found, initBody(file, decl)...)
			}
		}
	}
	if inits != 1 {
		found = append(found, fmt.Sprintf("%s has %d func init, want 1", dir, inits))
	}
	if registers != 1 {
		found = append(found, fmt.Sprintf("%s calls awsruntime.Register %d times, want 1", dir, registers))
	}
	return found, nil
}

// initBody checks that init is the one registration call and that building its
// argument runs nothing.
func initBody(file sourceFile, decl *ast.FuncDecl) []string {
	if len(decl.Body.List) != 1 {
		return []string{fmt.Sprintf("%s: init holds %d statements, want the Register call alone", file.at(decl), len(decl.Body.List))}
	}
	statement, ok := decl.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return []string{file.at(decl) + ": the statement in init is not awsruntime.Register"}
	}
	call, ok := statement.X.(*ast.CallExpr)
	if !ok || callName(call) != "awsruntime.Register" {
		return []string{file.at(decl) + ": the statement in init is not awsruntime.Register"}
	}
	var found []string
	for _, argument := range call.Args {
		found = append(found, loadTimeCalls(file, argument)...)
	}
	return found
}

// loadTimeCalls reports calls under node that run when node is evaluated.
// A function literal's body runs later, so it is skipped.
func loadTimeCalls(file sourceFile, node ast.Node) []string {
	var found []string
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			found = append(found, fmt.Sprintf("%s calls %s while the package loads", file.at(n), callName(n)))
		}
		return true
	})
	return found
}

// callName returns "pkg.Func" or "Func" for a call, else "a function value".
func callName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		if x, ok := fun.X.(*ast.Ident); ok {
			return x.Name + "." + fun.Sel.Name
		}
		return fun.Sel.Name
	}
	return "a function value"
}

// TestRuntimeBindPackages covers every runtimebind package, including those
// added after the scoped rules were removed.
func TestRuntimeBindPackages(t *testing.T) {
	t.Parallel()
	repo, parsed := loadLedger(t)
	members := parsed.members
	var dirs []string
	for dir := range repo.packages {
		if strings.HasPrefix(dir, awsServiceTree) && path.Base(dir) == "runtimebind" {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	for _, member := range memberDirs(t, members, "25388ea7ca", "2f1c254cf6", "7eb5579083", "fec48a138a") {
		if !slices.Contains(dirs, member) {
			t.Fatalf("ledger member %s is not a checked runtimebind package", member)
		}
	}
	for _, dir := range dirs {
		found, err := initShape(repoRoot, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, finding := range found {
			t.Error(finding)
		}
	}
}

func TestAWSServicePackagesDoNotWrite(t *testing.T) {
	t.Parallel()
	repo, parsed := loadLedger(t)
	members := parsed.members
	for _, member := range memberDirs(t, members, "ea8439e31a", "ddf3ef0d52", "5086e59942") {
		if !strings.HasPrefix(member, awsServiceTree) || repo.packages[member] == nil {
			t.Fatalf("ledger member %s is outside the checked tree", member)
		}
	}
	for _, finding := range repo.writeSideImports() {
		t.Error(finding)
	}
}

// commandAWSClosureImports returns findings for every package under go/cmd/...
// whose production or test import closure reaches internal/collector/awscloud
// or the heavy AWS SDK v2 packages (service/..., config, credentials/stscreds),
// along with the count of checked packages under go/cmd/....
//
// Because r.reach expands repository-internal packages only (not external
// module dependency graphs), external entrypoints that transitively pull in
// AWS SDK service clients (config, credentials/stscreds) are banned directly
// alongside aws-sdk-go-v2/service/....
func (r *repository) commandAWSClosureImports() ([]string, int) {
	isForbidden := func(imported string) bool {
		return matches(imported, awsCloudTree) ||
			matches(imported, awsSDKServicePkg) ||
			matches(imported, awsSDKConfigPkg) ||
			matches(imported, awsSDKSTSCredsPkg)
	}
	cmds := r.subjects(cmdTree)
	var found []string
	for _, dir := range cmds {
		pkg := r.packages[dir]
		for imported := range r.reach(dir) {
			if !isForbidden(imported) {
				continue
			}
			where := pkg.prod[imported]
			if where == "" {
				where = dir + " (indirectly)"
			}
			found = append(found, fmt.Sprintf("%s imports %s", where, imported))
		}
		for _, testImports := range []map[string]string{pkg.test, pkg.xtest} {
			for direct, where := range testImports {
				if isForbidden(direct) {
					found = append(found, fmt.Sprintf("%s imports %s", where, direct))
					continue
				}
				if r.packages[direct] == nil {
					continue
				}
				for imported := range r.reach(direct) {
					if isForbidden(imported) {
						found = append(found, fmt.Sprintf("%s (indirectly via %s) imports %s", where, direct, imported))
					}
				}
			}
		}
	}
	slices.Sort(found)
	return found, len(cmds)
}

func TestAWSServiceImportBoundaries(t *testing.T) {
	t.Parallel()
	repo, _ := loadLedger(t)
	scanners := 0
	for dir := range repo.packages {
		if rest, ok := strings.CutPrefix(dir, awsServiceTree); ok && !strings.Contains(rest, "/") {
			scanners++
		}
	}
	if scanners < minScanners {
		t.Fatalf("found %d AWS scanner packages, want at least %d", scanners, minScanners)
	}
	for _, finding := range repo.serviceBoundaryImports() {
		t.Error(finding)
	}
}

func TestCmdPackagesDoNotImportAWSCloudOrSDK(t *testing.T) {
	t.Parallel()
	repo, err := loadRepository(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	findings, checked := repo.commandAWSClosureImports()
	if checked < minCmdPackages {
		t.Fatalf("checked %d packages under %s, want at least %d", checked, cmdTree, minCmdPackages)
	}
	for _, finding := range findings {
		t.Error(finding)
	}
}
