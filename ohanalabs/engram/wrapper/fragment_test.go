package wrapper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A graph as graphify writes it (order not sorted, an attribute with a decimal, nested metadata, a rationale node).
const fragGraph = `{"directed":false,"graph":{"schema_version":1},"nodes":[
 {"id":"worker_program_updatevote","label":"Program.UpdateVote()","file_type":"code","source_file":"worker/Program.cs","source_location":"L133","community":3,"metadata":{"scope_chain":["s1:0"]}},
 {"id":"worker_program","label":"Program","file_type":"code","source_file":"worker/Program.cs","source_location":"L13"},
 {"id":"note_1","label":"why","file_type":"rationale","source_file":"worker/Program.cs","source_location":"L9"}],
 "links":[
 {"source":"worker_program","target":"worker_program_updatevote","relation":"contains","confidence_score":1.0,"weight":1.0},
 {"source":"worker_program","target":"worker_program_updatevote","relation":"calls","confidence_score":0.5}]}`

func frag(t *testing.T, raw string, noInput bool) (map[string]any, []byte) {
	t.Helper()
	e := env(t, tree(t))
	r := Result{Files: []string{"worker/Program.cs"}, NoInput: noInput}
	if raw != "" {
		r.Graph = []byte(raw)
	}
	var buf bytes.Buffer
	if err := WriteFragment(&buf, e, "graphify-index", "graphify-code-graph", r, time.Unix(0, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	return m, buf.Bytes()
}

// Design 14.13: nodes verbatim plus type = file_type; links verbatim as edges; metadata.analyzer = graphify-index.
func TestFragmentPrintsTheGraph(t *testing.T) {
	m, _ := frag(t, fragGraph, false)
	nodes, edges := m["nodes"].([]any), m["edges"].([]any)
	if len(nodes) != 3 || len(edges) != 2 {
		t.Fatalf("nodes %d edges %d", len(nodes), len(edges))
	}
	if m["scanned_files"] == nil || m["scannedFiles"] != nil {
		t.Errorf("the contract key is scanned_files: %v", m)
	}
	byID := map[string]map[string]any{}
	for _, n := range nodes {
		nm := n.(map[string]any)
		byID[nm["id"].(string)] = nm
	}
	uv := byID["worker_program_updatevote"]
	if uv["type"] != "code" || uv["file_type"] != "code" || uv["label"] != "Program.UpdateVote()" || uv["source_location"] != "L133" ||
		uv["source_file"] != "worker/Program.cs" || uv["community"].(float64) != 3 {
		t.Errorf("node not verbatim + type: %v", uv)
	}
	if byID["note_1"]["type"] != "rationale" {
		t.Errorf("type follows file_type: %v", byID["note_1"])
	}
	if got := m["metadata"].(map[string]any)["analyzer"]; got != "graphify-index" {
		t.Errorf("metadata.analyzer %v", got)
	}
}

// Sorted by id / (source, target, relation); numbers keep their text; the same graph in another emit order is the same bytes.
func TestFragmentIsDeterministic(t *testing.T) {
	_, a := frag(t, fragGraph, false)
	_, b := frag(t, fragGraph, false)
	if !bytes.Equal(a, b) {
		t.Fatal("two runs, two byte strings")
	}
	var g map[string]json.RawMessage
	json.Unmarshal([]byte(fragGraph), &g)
	var ns, ls []json.RawMessage
	json.Unmarshal(g["nodes"], &ns)
	json.Unmarshal(g["links"], &ls)
	for i, j := 0, len(ns)-1; i < j; i, j = i+1, j-1 {
		ns[i], ns[j] = ns[j], ns[i]
	}
	ls[0], ls[1] = ls[1], ls[0]
	nb, _ := json.Marshal(ns)
	lb, _ := json.Marshal(ls)
	_, c := frag(t, fmt.Sprintf(`{"nodes":%s,"links":%s}`, nb, lb), false)
	_, d := frag(t, fragGraph, false)
	if !bytes.Equal(c, d) {
		t.Errorf("graphify's emit order changed the fragment:\n%s\n%s", c, d)
	}
	if !strings.Contains(string(a), `"confidence_score":1.0`) || !strings.Contains(string(a), `"weight":1.0`) {
		t.Errorf("a number must keep its text (1.0): %s", a)
	}
	i1, i2 := strings.Index(string(a), `"id":"note_1"`), strings.Index(string(a), `"id":"worker_program"`)
	if !(i1 >= 0 && i1 < i2) {
		t.Errorf("nodes are sorted by id")
	}
	if calls, contains := strings.Index(string(a), `"relation":"calls"`), strings.Index(string(a), `"relation":"contains"`); !(calls >= 0 && calls < contains) {
		t.Errorf("edges are sorted by relation within a pair")
	}
}

// No input (empty tree) and no graph stay the empty fragment of before.
func TestFragmentNoInputStaysEmpty(t *testing.T) {
	m, _ := frag(t, "", true)
	if len(m["nodes"].([]any)) != 0 || len(m["edges"].([]any)) != 0 || m["metadata"].(map[string]any)["no_input"] != true {
		t.Errorf("no input: %v", m)
	}
}

// A graph over the ingest cap prints empty nodes and edges and says so; it never fails the run.
func TestFragmentOverTheCap(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	var sb strings.Builder
	sb.WriteString(`{"nodes":[`)
	for i := 0; i < 34; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"id":"n%d","label":"%s","file_type":"code"}`, i, big)
	}
	sb.WriteString(`],"links":[]}`)
	m, b := frag(t, sb.String(), false)
	if len(b) > MaxFragmentBytes || len(m["nodes"].([]any)) != 0 {
		t.Fatalf("over the cap must print empty (%d bytes, %d nodes)", len(b), len(m["nodes"].([]any)))
	}
	w, _ := m["metadata"].(map[string]any)["warnings"].([]any)
	if len(w) != 1 || w[0] != WarnOverCap {
		t.Errorf("warnings %v", w)
	}
}

// A graph the fragment cannot carry is printed empty with the reason, not a failed run.
func TestFragmentUnreadableGraph(t *testing.T) {
	m, _ := frag(t, `{"nodes":[{"label":"no id"}],"links":[]}`, false)
	w, _ := m["metadata"].(map[string]any)["warnings"].([]any)
	if len(m["nodes"].([]any)) != 0 || len(w) != 1 || !strings.Contains(w[0].(string), "no id") {
		t.Errorf("%v %v", m["nodes"], w)
	}
}

// The fragment of two runs of the same tree is byte-identical although the wall clock differs (engram-fragments compares
// the sha256 of a rerun of the same execution; a stamped analyzed_at / duration_ms made it 409).
func TestFragmentIgnoresWallClock(t *testing.T) {
	run := func(started, now time.Time) []byte {
		e := Env{RepoNodeID: "repo-1", RepoSHA: "6ffb0a55c89c509b6abd7eb0372eec0ad6a7aa0f"}
		var buf bytes.Buffer
		if err := WriteFragment(&buf, e, "graphify-index", "graphify-code-graph", Result{Graph: []byte(fragGraph), Files: []string{"a.py"}}, started, now); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	a := run(time.Unix(0, 0), time.Unix(1, 0))
	b := run(time.Unix(1700000000, 0), time.Unix(1700000977, 5e8))
	if !bytes.Equal(a, b) {
		t.Fatalf("the wall clock reached the fragment:\n%s\n%s", a, b)
	}
	if !strings.Contains(string(a), `"analyzed_at":"`+FixedAnalyzedAt+`"`) || !strings.Contains(string(a), `"duration_ms":0`) {
		t.Errorf("fixed stamp missing: %s", a)
	}
}
