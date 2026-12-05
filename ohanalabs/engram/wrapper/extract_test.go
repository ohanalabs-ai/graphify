package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type call struct {
	dir, name string
	env, args []string
}

// fake records the call; on success it writes graphify-out/graph.json into the tree it was given, as graphify does.
type fake struct {
	calls []call
	code  int
	graph string
}

func (f *fake) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, int, error) {
	f.calls = append(f.calls, call{dir, name, env, args})
	if f.code == 0 && f.graph != "" {
		os.MkdirAll(filepath.Join(args[1], "graphify-out"), 0o755)
		os.WriteFile(filepath.Join(args[1], "graphify-out", "graph.json"), []byte(f.graph), 0o644)
	}
	return nil, f.code, nil
}

const graph = `{"directed":false,"nodes":[{"id":"a"},{"id":"b"}],"links":[{"source":"a","target":"b"}]}`

func tree(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	for p, c := range map[string]string{"worker/Program.cs": "class P{}", "vote/app.py": "x=1", ".git/HEAD": "ref",
		"graphify-out/graph.json": `{"stale":true}`, "sub/graphify-out/x": "stale"} {
		os.MkdirAll(filepath.Join(d, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(d, p), []byte(c), 0o644)
	}
	return d
}

func env(t *testing.T, root string) Env {
	e, err := ReadEnv(func(k string) string {
		return map[string]string{"REPO_NODE_ID": "devsecops::repo::github.com/o/r", "REPO_SHA": strings.Repeat("b", 40),
			"REPO_ROOT": root, "ENGRAM_OUT": t.TempDir()}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestExtractCopiesTreeAndCollectsTheGraph(t *testing.T) {
	root := tree(t)
	e := env(t, root)
	f := &fake{graph: graph}
	r, err := Extract(context.Background(), e, f)
	if err != nil {
		t.Fatal(err)
	}
	copyDir := filepath.Join(e.Scratch(), "tree")
	if len(f.calls) != 1 || strings.Join(f.calls[0].args, " ") != "extract "+copyDir+" --code-only --force" {
		t.Fatalf("want `graphify extract <scratch copy> --code-only --force`, got %+v", f.calls)
	}
	if f.calls[0].dir != e.Scratch() {
		t.Errorf("graphify must run in scratch, ran in %s", f.calls[0].dir)
	}
	if strings.Join(r.Files, ",") != "vote/app.py,worker/Program.cs" {
		t.Errorf("copied files: without .git and every graphify-out/ (a committed graph would be reused), got %v", r.Files)
	}
	if _, err := os.Stat(filepath.Join(root, "graphify-out", "graph.json")); err != nil {
		t.Errorf("the read-only checkout must not be touched: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(e.Out, "code-graph.json"))
	if err != nil || string(b) != graph {
		t.Errorf("code-graph.json = graphify's graph.json, byte for byte: %q %v", b, err)
	}
	if r.Nodes != 2 || r.Edges != 1 || r.Outcome.WrapperExit != 0 {
		t.Errorf("result: %+v", r)
	}
	if len(f.calls[0].env) != 5 {
		t.Errorf("only PATH, HOME, TMPDIR, XDG_CACHE_HOME, LC_ALL are passed, got %v", f.calls[0].env)
	}
}

func TestExtractFailures(t *testing.T) {
	for name, f := range map[string]*fake{"graphify exit 1": {code: 1, graph: graph}, "exit 0, no graph.json": {}, "graph.json not JSON": {graph: "nope"}} {
		e := env(t, tree(t))
		r, err := Extract(context.Background(), e, f)
		if err != nil {
			t.Fatal(err)
		}
		if r.Outcome.WrapperExit != 2 {
			t.Errorf("MUST FAIL: %s -> exit 2, got %+v", name, r.Outcome)
		}
		if _, err := os.Stat(filepath.Join(e.Out, "code-graph.json")); err == nil {
			t.Errorf("MUST FAIL: %s wrote code-graph.json", name)
		}
	}
}

func TestExtractNoInput(t *testing.T) {
	e := env(t, t.TempDir())
	f := &fake{graph: graph}
	r, err := Extract(context.Background(), e, f)
	if err != nil {
		t.Fatal(err)
	}
	if !r.NoInput || len(f.calls) != 0 {
		t.Errorf("MUST FAIL: an empty tree is no-input and graphify is not run, got %+v, %d calls", r, len(f.calls))
	}
	var buf bytes.Buffer
	WriteFragment(&buf, e, "graphify-index", "c", r, time.Now(), time.Now())
	var m map[string]any
	json.Unmarshal(buf.Bytes(), &m)
	md := m["metadata"].(map[string]any)
	if md["no_input"] != true || md["files_scanned"].(float64) != 0 || md["partial"] != nil {
		t.Errorf("no-input fragment: %s", buf.Bytes())
	}
}

func TestReadEnv(t *testing.T) {
	if _, err := ReadEnv(func(string) string { return "" }); err != ErrNoRepoNodeID {
		t.Errorf("MUST FAIL: no REPO_NODE_ID is fatal, got %v", err)
	}
}

func TestDiagKeepsTheTail(t *testing.T) {
	d := NewDiag()
	d.Write([]byte(strings.Repeat("a", DiagMax)))
	d.Write([]byte("graphify: the reason\n"))
	if b := d.Bytes(); len(b) != DiagMax || !strings.HasSuffix(string(b), "graphify: the reason\n") {
		t.Errorf("the tail keeps the LAST %d bytes, got %d", DiagMax, len(b))
	}
	e := env(t, tree(t))
	if err := d.WriteFile(e); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(e.Out, "diagnostics.txt")); !bytes.Equal(got, d.Bytes()) {
		t.Errorf("diagnostics.txt = the tail")
	}
}

func TestManifestDeclaresDiagnostics(t *testing.T) {
	b, _ := os.ReadFile("../engram-analyzer.yaml")
	if !bytes.Contains(b, []byte("path: diagnostics.txt")) {
		t.Errorf("engram-analyzer.yaml must declare diagnostics.txt (the runner collects only declared paths)")
	}
}
