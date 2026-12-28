// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"testing"
)

func TestHeaderLanguageDetection(t *testing.T) {
	cases := []struct {
		name     string
		relPath  string
		lang     string
		src      string
		wantLang string
	}{
		{
			name:     "pure C struct field named operator",
			relPath:  "inc/expr.h",
			lang:     "c",
			src:      "struct expr { int operator; };\n",
			wantLang: "c",
		},
		{
			name:     "pure C parameter named operator",
			relPath:  "inc/eval.h",
			lang:     "c",
			src:      "int eval(int operator, int a);\n",
			wantLang: "c",
		},
		{
			name:     "pure C variable assignment named operator",
			relPath:  "inc/assign.h",
			lang:     "c",
			src:      "static int run(void) { int operator = 1; return operator; }\n",
			wantLang: "c",
		},
		{
			name:    "pure C header with extern C guard and C++ comments",
			relPath: "inc/api.h",
			lang:    "c",
			src: `#ifndef API_H
#define API_H
#ifdef __cplusplus
extern "C" {
#endif
/* class FakeClass { public: bool operator==(const FakeClass&); }; */
// namespace fake { template<typename T> void f(); }
// #include <vector>
#include <stdint.h>
struct item {
    int operator;
    int class;
};
static const char *doc = "class Foo { std::vector<int> v; bool operator==(int); }";
int eval_item(struct item *it, int operator);
#ifdef __cplusplus
}
#endif
#endif
`,
			wantLang: "c",
		},
		{
			name:     "cpp class declaration",
			relPath:  "inc/widget.h",
			lang:     "c",
			src:      "class Widget {\npublic:\n    int value();\n};\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp template declaration",
			relPath:  "inc/box.h",
			lang:     "c",
			src:      "template <typename T>\nstruct Box { T item; };\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp namespace",
			relPath:  "inc/ns.h",
			lang:     "c",
			src:      "namespace acme {\nint compute();\n}\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp std vector include and scope",
			relPath:  "inc/vec.h",
			lang:     "c",
			src:      "#include <vector>\nint count(std::vector<int> v);\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp public access specifier",
			relPath:  "inc/access.h",
			lang:     "c",
			src:      "struct Holder {\npublic:\n    int x;\n};\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp operator spaceship overload",
			relPath:  "inc/cmp.h",
			lang:     "c",
			src:      "struct Token { int id; };\nint operator<=>(struct Token a, struct Token b);\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp operator array new overload",
			relPath:  "inc/alloc.h",
			lang:     "c",
			src:      "void* operator new[](unsigned long sz);\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp operator subscript overload",
			relPath:  "inc/functor.h",
			lang:     "c",
			src:      "struct Fn { int operator[](int i); };\n",
			wantLang: "cpp",
		},
		{
			name:     "cpp operator pointer-to-member overload",
			relPath:  "inc/ptm.h",
			lang:     "c",
			src:      "struct Ptr { int operator->*(int m); };\n",
			wantLang: "cpp",
		},
		{
			name:     "non-header .c file unchanged even with class text",
			relPath:  "src/plain.c",
			lang:     "c",
			src:      "class Widget {};\n",
			wantLang: "c",
		},
		{
			name:     "non-c language unchanged",
			relPath:  "inc/widget.h",
			lang:     "cpp",
			src:      "struct expr { int operator; };\n",
			wantLang: "cpp",
		},
		{
			name:     "pure C operator comparison and compound assignment stay C",
			relPath:  "inc/probe.h",
			lang:     "c",
			src:      "int eval(int operator, int a) { if (operator == a) { operator += 1; } return operator != a; }\n",
			wantLang: "c",
		},
		{
			name:    "pure C operator with parenthesized and cast operands stays C",
			relPath: "inc/probe_paren.h",
			lang:    "c",
			src: `int eval_parens(int operator, int a, int b, int mask, int flag, int n, int limit) {
    int operator_init = 0;
    int *p = 0;
    operator = (a);
    operator = (int)b;
    operator += (1);
    if (operator == (a + b)) { return 1; }
    if (operator==(a+b)) { return 1; }
    if (operator < (limit)) { return 1; }
    if (operator && (flag)) { return 1; }
    while (operator != (a)) { break; }
    if (flag) return operator == (int)a;
    if (mask) return operator * (a + b);
    if (n) return operator & (mask);
    return operator << (n);
}
int init_decl(int x, int y) {
    int operator = (x);
    int *q = (int *)0;
    (void)operator;
    (void)q;
    return y;
}
`,
			wantLang: "c",
		},
		{
			name:    "pure C operator operand, continuation, for-cond, and array-init expressions stay C",
			relPath: "inc/probe_cont.h",
			lang:    "c",
			src: `int helper(int v);
int eval_cont(int operator, int a, int b, int c, int mask, int n) {
    int i;
    int vals[] = { a + operator * (b) };
    int r =
        b + operator * (c);
    int s = a
        + operator * (b);
    for (i = 0; i + operator < (n); i++) {
        a + operator * (b);
        mask & operator * (b);
    }
    helper(
        b + operator * (c)
    );
    if (
        b + operator < (n)
    ) {
        return
            b + operator * (c);
    }
    return vals[0] + r + s;
}
`,
			wantLang: "c",
		},
		{
			name:     "C++ operator delete[] declaration classifies as C++",
			relPath:  "inc/ops.h",
			lang:     "c",
			src:      "void operator delete[](void *p);\n",
			wantLang: "cpp",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectHeaderLanguage(tc.relPath, tc.lang, []byte(tc.src))
			if got != tc.wantLang {
				t.Errorf("detectHeaderLanguage(%q, %q) = %q, want %q", tc.relPath, tc.lang, got, tc.wantLang)
			}
		})
	}
}

func TestHeaderLanguageIndexWorktree(t *testing.T) {
	cHeaders := map[string]string{
		"inc/expr.h": `struct expr {
    int operator;
};
int eval(int operator, int a) {
    if (operator == a) {
        operator += 1;
    }
    return operator + a;
}
`,
		"inc/guarded.h": `#ifndef GUARDED_H
#define GUARDED_H
#ifdef __cplusplus
extern "C" {
#endif
/* class CommentedOut { public: std::vector<int> v; }; */
#include <stdint.h>
int guarded_fn(int operator) {
    return operator;
}
#ifdef __cplusplus
}
#endif
#endif
`,
	}

	cppHeaders := map[string]string{
		"inc/widget.h": `class Widget {
public:
    int value() { return 1; }
};
`,
		"inc/template_box.h": `template <typename T>
struct Box {
    T item;
};
`,
		"inc/ns.h": `namespace acme {
int compute() { return 2; }
}
`,
		"inc/vec.h": `#include <vector>
int count(std::vector<int> v) { return 0; }
`,
		"inc/op_sub.h": `struct Arr {
    int data[4];
    int operator[](int idx) { return data[idx]; }
};
`,
		"inc/op_new_arr.h": `void* operator new[](unsigned long sz) {
    return 0;
}
`,
	}

	repoDir := t.TempDir()
	for rel, content := range cHeaders {
		writeTestFile(t, repoDir, rel, content)
	}
	for rel, content := range cppHeaders {
		writeTestFile(t, repoDir, rel, content)
	}

	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "header_lang.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.IndexWorktree(context.Background(), IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	checkLang := func(paths map[string]string, wantLang string) {
		t.Helper()
		for rel := range paths {
			var fileLang string
			if err := store.reader.QueryRow(`SELECT language FROM files WHERE path = ?`, rel).Scan(&fileLang); err != nil {
				t.Fatalf("files row missing for %q: %v", rel, err)
			}
			if fileLang != wantLang {
				t.Errorf("files.language for %q = %q, want %q", rel, fileLang, wantLang)
			}

			rows, err := store.reader.Query(`SELECT uid, language FROM nodes WHERE path = ?`, rel)
			if err != nil {
				t.Fatalf("nodes query for %q: %v", rel, err)
			}
			for rows.Next() {
				var uid, nodeLang string
				if err := rows.Scan(&uid, &nodeLang); err != nil {
					t.Fatalf("scan node for %q: %v", rel, err)
				}
				if nodeLang != wantLang {
					t.Errorf("nodes.language for %q (%s) = %q, want %q", rel, uid, nodeLang, wantLang)
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("nodes rows err for %q: %v", rel, err)
			}
			if err := rows.Close(); err != nil {
				t.Fatalf("close rows for %q: %v", rel, err)
			}
		}
	}

	checkLang(cHeaders, "c")
	checkLang(cppHeaders, "cpp")
}
