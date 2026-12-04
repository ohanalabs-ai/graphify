package wrapper

import (
	"encoding/json"
	"io"
	"time"
)

// Fragment is the one contract-v1 document on stdout (vionix-codegraph-analyzer schema/subgraph.schema.json). The index
// mode contributes no graph facts: its product is the code-graph artifact, so nodes and edges are empty.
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

// WriteFragment prints the fragment of an extract run.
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
	md := Metadata{Analyzer: analyzer, Version: v, Image: img, Revision: Revision, AnalyzerRuntime: Runtime,
		Phase: "source", SubPhase: "code", Check: check,
		AnalyzedAt: now.UTC().Format(time.RFC3339), DurationMS: now.Sub(started).Milliseconds(), FilesScanned: len(files),
		Partial: r.Outcome.WrapperExit == 1, NoInput: r.NoInput}
	if r.Outcome.Warning != "" {
		md.Warnings = []string{r.Outcome.Warning}
	}
	enc := json.NewEncoder(w)
	return enc.Encode(Fragment{Repo: e.RepoNodeID, SHA: e.RepoSHA, ScannedFiles: files, Nodes: []any{}, Edges: []any{}, Metadata: md})
}
