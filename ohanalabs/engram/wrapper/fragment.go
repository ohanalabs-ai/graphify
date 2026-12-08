package wrapper

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// MaxFragmentBytes is the ingest side's cap on one fragment (graphjson.MaxBytes, 32 MiB): a bigger one is rejected `size`.
const MaxFragmentBytes = 32 << 20

// WarnOverCap is the metadata warning of a graph too big to print as a fragment (the code-graph artifact is still kept).
const WarnOverCap = "code-graph over the cap, not ingested"

// Fragment is the one contract-v1 document on stdout (vionix-codegraph-analyzer schema/subgraph.schema.json). Since
// vionix-engram design 14.13 the index mode prints its graph.json as the fragment (nodes verbatim plus `type`, `links` as
// `edges`), so the existing fragment lane ingests it; the code-graph artifact is unchanged. A graph over MaxFragmentBytes, or a
// run with no graph (no input), prints empty nodes and edges.
type Fragment struct {
	Repo         string   `json:"repo"`
	SHA          string   `json:"sha"`
	ScannedFiles []string `json:"scanned_files"`
	Nodes        []any    `json:"nodes"`
	Edges        []any    `json:"edges"`
	Metadata     Metadata `json:"metadata"`
}

// Metadata is the fragment's metadata block (additionalProperties: false in the schema: only these keys).
type Metadata struct {
	Analyzer        string   `json:"analyzer"`
	Version         string   `json:"version"`
	Image           string   `json:"image"`
	Revision        string   `json:"revision,omitempty"`
	AnalyzerRuntime string   `json:"analyzer_runtime,omitempty"`
	Phase           string   `json:"phase"`
	SubPhase        string   `json:"sub_phase"`
	Check           string   `json:"check"`
	AnalyzedAt      string   `json:"analyzed_at"`
	DurationMS      int64    `json:"duration_ms"`
	FilesScanned    int      `json:"files_scanned"`
	Partial         bool     `json:"partial,omitempty"`
	NoInput         bool     `json:"no_input,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// Build identity, for debugging a run from its fragment alone (owner 2026-12-04: "let's not forget any of these details").
var (
	// DefaultVersion is the wrapper version, equal to engram-analyzer.yaml `version` (a test keeps them equal).
	// ANALYZER_VERSION wins when the runner sets it.
	DefaultVersion = "v0.1.0"
	// Revision is the fork commit the image was built from: -ldflags -X main.revision=$VCS_REF (CI: GITHUB_SHA).
	// The published tag follows from it: vionix-main-<Revision[:7]>. "unknown" for a local build.
	Revision = "unknown"
	// ImageRepo is the image repository baked at build time (-X main.image); ANALYZER_IMAGE wins when set.
	ImageRepo = ""
	// Runtime is metadata.analyzer_runtime: the wrapper's Go version and the tool's own --version line (set by main).
	Runtime = ""
)

// Fixed stamp of the index fragment. engram-fragments keeps create-only receipts keyed by the content-addressed execution
// id and compares the fragment's sha256, so a rerun of the same execution (the index retry, J3, attempt + 1, reuses the id)
// must print the same bytes; a wall-clock analyzed_at / duration_ms made every rerun answer 409 "completed differently"
// (found 2026-12-07). The schema requires both keys, so they stay, with a constant (the epoch, 0 ms); the real values go to
// diagnostics.txt. Nothing reads them from the graph (the ingest ignores analyzed_at).
const (
	FixedAnalyzedAt = "1970-01-01T00:00:00Z"
	FixedDurationMS = int64(0)
)

// WriteFragment prints the fragment of an extract run. The run's real start and end are logged to Stderr (so they reach
// diagnostics.txt), never written into the fragment: see FixedAnalyzedAt.
func WriteFragment(w io.Writer, e Env, analyzer, check string, r Result, started, now time.Time) error {
	v := e.Version
	if v == "" {
		v = DefaultVersion
	}
	files := r.Files
	if files == nil {
		files = []string{}
	}
	img := e.Image
	if img == "" {
		img = ImageRepo
	}
	fmt.Fprintf(Stderr, "graphify-engram fragment: analyzed_at=%s duration_ms=%d (not in the fragment: it carries %s and %d so a rerun is byte-identical)\n",
		now.UTC().Format(time.RFC3339), now.Sub(started).Milliseconds(), FixedAnalyzedAt, FixedDurationMS)
	md := Metadata{Analyzer: analyzer, Version: v, Image: img, Revision: Revision, AnalyzerRuntime: Runtime,
		Phase: "source", SubPhase: "code", Check: check,
		AnalyzedAt: FixedAnalyzedAt, DurationMS: FixedDurationMS, FilesScanned: len(files),
		Partial: r.Outcome.WrapperExit == 1, NoInput: r.NoInput}
	if r.Outcome.Warning != "" {
		md.Warnings = []string{r.Outcome.Warning}
	}
	nodes, edges, err := graphParts(r.Graph)
	if err != nil { // the graph was checked as JSON by Extract; a shape the fragment cannot carry is printed empty, with the reason
		md.Warnings = append(md.Warnings, "code-graph not ingested: "+err.Error())
		nodes, edges = []any{}, []any{}
	}
	frag := Fragment{Repo: e.RepoNodeID, SHA: e.RepoSHA, ScannedFiles: files, Nodes: nodes, Edges: edges, Metadata: md}
	b, err := encode(frag)
	if err != nil {
		return err
	}
	if len(b) > MaxFragmentBytes {
		frag.Nodes, frag.Edges = []any{}, []any{}
		frag.Metadata.Warnings = append(append([]string(nil), md.Warnings...), WarnOverCap)
		if b, err = encode(frag); err != nil {
			return err
		}
	}
	_, err = w.Write(b)
	return err
}

func encode(f Fragment) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(f); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// graphParts turns graphify's graph.json into the fragment's nodes and edges: every node verbatim plus `type` = its
// `file_type` (code | concept | rationale; "concept" when it has none); `links` verbatim as edges. Numbers keep their text
// (json.Number); nodes are sorted by id and edges by (source, target, relation), stably, so the bytes do not depend on
// graphify's emit order. nil graph (no input) -> empty, non-nil slices.
func graphParts(raw []byte) (nodes, edges []any, err error) {
	nodes, edges = []any{}, []any{}
	if len(raw) == 0 {
		return nodes, edges, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var g struct {
		Nodes []map[string]any `json:"nodes"`
		Links []map[string]any `json:"links"`
	}
	if err := dec.Decode(&g); err != nil {
		return nil, nil, fmt.Errorf("graph.json: %w", err)
	}
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	for _, n := range g.Nodes {
		if str(n, "id") == "" {
			return nil, nil, fmt.Errorf("a node has no id")
		}
		ft := str(n, "file_type")
		if ft == "" {
			ft = "concept"
		}
		n["type"] = ft
	}
	sort.SliceStable(g.Nodes, func(i, j int) bool { return str(g.Nodes[i], "id") < str(g.Nodes[j], "id") })
	sort.SliceStable(g.Links, func(i, j int) bool {
		a, b := g.Links[i], g.Links[j]
		return strings.Join([]string{str(a, "source"), str(a, "target"), str(a, "relation")}, "\x00") <
			strings.Join([]string{str(b, "source"), str(b, "target"), str(b, "relation")}, "\x00")
	})
	for _, n := range g.Nodes {
		nodes = append(nodes, n)
	}
	for _, l := range g.Links {
		edges = append(edges, l)
	}
	return nodes, edges, nil
}
