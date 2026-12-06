package wrapper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// the voting app's labels, as the G capture's graph.json had them (§14.7 G2): methods are `Class.Method()`.
const labelsGraph = `{"nodes":[{"label":"Program"},{"label":"Program.Main()"},{"label":"Program.UpdateVote()"},{"label":"getVotes()"},` +
	`{"label":"Foo.Save()"},{"label":"Bar.Save()"},{"label":"Run()"},{"label":"Svc.Run()"}],"links":[]}`

func q(row string, tokens ...string) string {
	b, _ := json.Marshal(Query{Row: row, ArgvTokens: tokens, Limit: 20, Depth: 2, Budget: 16000})
	return string(b)
}

func TestParseQueryAcceptsOneGraphifyVerb(t *testing.T) {
	for tok, want := range map[string]Verb{
		"--gquery=what does UpdateVote do": {"query", []string{"what does UpdateVote do"}},
		"--gexplain=UpdateVote":            {"explain", []string{"UpdateVote"}},
		"--gaffected=UpdateVote":           {"affected", []string{"UpdateVote"}},
		"--gpath=Main,UpdateVote":          {"path", []string{"Main", "UpdateVote"}},
	} {
		_, v, err := ParseQuery(q("E2", tok))
		if err != nil || v.Name != want.Name || strings.Join(v.Args, "|") != strings.Join(want.Args, "|") {
			t.Errorf("%s: %+v %v", tok, v, err)
		}
	}
}

func TestParseQueryRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":            "",
		"not json":         "x",
		"a ripwire token":  q("T1", "--callers=UpdateVote", "--json"),
		"two verbs":        q("T1", "--gexplain=A", "--gaffected=A"),
		"no token":         q("T1"),
		"bad row":          q("Z9", "--gexplain=A"),
		"path one symbol":  q("T3", "--gpath=Main"),
		"path three":       q("T3", "--gpath=A,B,C"),
		"control char":     q("E2", "--gquery=a\x01b"),
		"unknown member":   `{"row":"T1","argvTokens":["--gexplain=A"],"limit":1,"depth":1,"budget":1,"x":1}`,
		"limit too big":    `{"row":"T1","argvTokens":["--gexplain=A"],"limit":101,"depth":1,"budget":1}`,
		"missing budget":   `{"row":"T1","argvTokens":["--gexplain=A"],"limit":1,"depth":1}`,
		"oversize request": q("E2", "--gquery="+strings.Repeat("a", 5000)),
	} {
		if _, _, err := ParseQuery(raw); !errors.Is(err, ErrBadQuery) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}

func TestResolve(t *testing.T) {
	labels, err := graphLabels([]byte(labelsGraph))
	if err != nil {
		t.Fatal(err)
	}
	for sym, want := range map[string]Resolution{
		"UpdateVote":           {Label: "Program.UpdateVote()"},
		"Program.UpdateVote()": {Label: "Program.UpdateVote()"},
		"getVotes":             {Label: "getVotes()"},
		"Program":              {Label: "Program"}, // a class is itself, not a suffix of another label
		"Run":                  {Label: "Run()"},   // an exact label wins over Svc.Run()
		"Save":                 {Candidates: []string{"Bar.Save()", "Foo.Save()"}},
		"Nope":                 {},
	} {
		got := Resolve(labels, sym)
		if got.Label != want.Label || strings.Join(got.Candidates, ",") != strings.Join(want.Candidates, ",") {
			t.Errorf("%s: %+v, want %+v", sym, got, want)
		}
	}
}

type gfake struct {
	args []string
	dir  string
	out  string
	code int
}

func (f *gfake) Run(_ context.Context, dir string, _ []string, name string, args ...string) ([]byte, int, error) {
	f.dir = dir
	f.args = append([]string{name}, args...)
	return []byte(f.out), f.code, nil
}

func stage(t *testing.T, graph string) (Env, string) {
	t.Helper()
	root := t.TempDir()
	e := env(t, root)
	e.Out = filepath.Join(root, "out")
	g := filepath.Join(root, "code-graph") // the runner stages it with no extension (live 2026-12-06)
	if err := os.WriteFile(g, []byte(graph), 0o644); err != nil {
		t.Fatal(err)
	}
	return e, g
}

func run(t *testing.T, f *gfake, graph, raw string) (QueryResult, Env, error) {
	t.Helper()
	e, g := stage(t, graph)
	qq, v, err := ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	r, err := RunQuery(context.Background(), e, f, qq, v, g)
	return r, e, err
}

// The symbol the agent typed reaches graphify as the exact label, as ONE argv element, and the stdout is kept byte for byte.
func TestRunQueryResolvesTheSymbolAndKeepsStdout(t *testing.T) {
	f := &gfake{out: "UPDATE VOTE text\n"}
	r, e, err := run(t, f, labelsGraph, q("E2", "--gexplain=UpdateVote"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.args, "|"); !strings.HasPrefix(got, "graphify|explain|Program.UpdateVote()|--graph|code-graph.json") {
		t.Errorf("argv %s", got)
	}
	if f.dir != filepath.Join(e.Scratch(), "graph") {
		t.Errorf("graphify ran in %s, want the scratch copy named code-graph.json", f.dir)
	}
	b, _ := os.ReadFile(filepath.Join(e.Out, "query-result"))
	sum := sha256.Sum256(b)
	if string(b) != f.out || r.Run.ResultSHA256 != hex.EncodeToString(sum[:]) || r.Run.Effect != "claims" || r.Outcome.WrapperExit != 0 ||
		len(r.Run.Resolved) != 1 || r.Run.Resolved[0] != "Program.UpdateVote()" || r.Run.Schema != RunSchema || r.Run.ResultFormat != "text" {
		t.Errorf("run %+v", r.Run)
	}
	var onDisk Run
	rb, _ := os.ReadFile(filepath.Join(e.Out, "query-run.json"))
	if err := json.Unmarshal(rb, &onDisk); err != nil || onDisk.ResultSHA256 != r.Run.ResultSHA256 {
		t.Errorf("query-run.json %v %+v", err, onDisk)
	}
}

func TestPathResolvesBothEndsAndQueryPassesTheQuestionThrough(t *testing.T) {
	f := &gfake{}
	if _, _, err := run(t, f, labelsGraph, q("T3", "--gpath=Main,UpdateVote")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.args[:4], "|"); got != "graphify|path|Program.Main()|Program.UpdateVote()" {
		t.Errorf("path argv %s", got)
	}
	f = &gfake{}
	if _, _, err := run(t, f, labelsGraph, q("E2", "--gquery=what does UpdateVote do")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.args[:3], "|"); got != "graphify|query|what does UpdateVote do" { // free text: no resolution
		t.Errorf("query argv %s", got)
	}
}

// No label, or several: a refused run that names why (the candidates), graphify is never started, the record is kept.
func TestUnresolvedSymbolIsARefusalNotAGuess(t *testing.T) {
	for sym, want := range map[string]string{"Save": `"Save" is ambiguous: Bar.Save(), Foo.Save()`, "Nope": `no node is labelled "Nope"`} {
		f := &gfake{}
		r, e, err := run(t, f, labelsGraph, q("E2", "--gexplain="+sym))
		if err != nil || f.args != nil || r.Outcome.WrapperExit != 1 || r.Run.Effect != "refused" || r.Run.Reason != want {
			t.Errorf("%s: %+v args %v err %v", sym, r.Run, f.args, err)
		}
		if _, err := os.Stat(filepath.Join(e.Out, "query-run.json")); err != nil {
			t.Errorf("%s: no record kept", sym)
		}
		if _, err := os.Stat(filepath.Join(e.Out, "query-result")); err != nil {
			t.Errorf("%s: a refused run keeps an (empty) result so the artifact set is whole", sym)
		}
	}
}

func TestGraphifyExitsMap(t *testing.T) {
	for _, tc := range []struct {
		code, wrapper int
		effect        string
	}{{0, 0, "claims"}, {4, 1, "refused"}, {1, 2, "failed"}, {-1, 2, "failed"}} {
		r, e, err := run(t, &gfake{out: "No exact match\nmore", code: tc.code}, labelsGraph, q("E2", "--gquery=x"))
		if err != nil || r.Outcome.WrapperExit != tc.wrapper || r.Run.Effect != tc.effect {
			t.Errorf("exit %d: %+v %v", tc.code, r.Run, err)
		}
		_, statErr := os.Stat(filepath.Join(e.Out, "query-result"))
		if (tc.wrapper == 2) != (statErr != nil) {
			t.Errorf("exit %d: query-result present=%v", tc.code, statErr == nil)
		}
		if tc.code == 4 && r.Run.Reason != "No exact match" {
			t.Errorf("reason %q", r.Run.Reason)
		}
	}
}

func TestRunQueryRefusesAMissingOrForeignGraph(t *testing.T) {
	e, _ := stage(t, labelsGraph)
	qq, v, _ := ParseQuery(q("E2", "--gquery=x"))
	if _, err := RunQuery(context.Background(), e, &gfake{}, qq, v, filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("a missing code-graph was accepted")
	}
	e2, g := stage(t, `{"links":[]}`)
	if _, err := RunQuery(context.Background(), e2, &gfake{}, qq, v, g); err == nil {
		t.Error("a graph without nodes was accepted")
	}
}

// Two identical runs write identical bytes (gate C1): no time, host or path in the record.
func TestRecordIsDeterministic(t *testing.T) {
	var recs [2]string
	for i := range recs {
		_, e, err := run(t, &gfake{out: "x"}, labelsGraph, q("E2", "--gexplain=UpdateVote"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(e.Out, "query-run.json"))
		recs[i] = string(b)
	}
	if recs[0] != recs[1] || strings.Contains(recs[0], "/tmp") {
		t.Errorf("records differ or carry a path:\n%s\n%s", recs[0], recs[1])
	}
}
