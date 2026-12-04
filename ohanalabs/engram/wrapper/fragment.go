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
	Analyzer     string   `json:"analyzer"`
	Version      string   `json:"version"`
	Image        string   `json:"image"`
	Phase        string   `json:"phase"`
	SubPhase     string   `json:"sub_phase"`
	Check        string   `json:"check"`
	AnalyzedAt   string   `json:"analyzed_at"`
	DurationMS   int64    `json:"duration_ms"`
	FilesScanned int      `json:"files_scanned"`
	Partial      bool     `json:"partial,omitempty"`
	NoInput      bool     `json:"no_input,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

// DefaultVersion is the compile-time version; ANALYZER_VERSION (the published tag) wins when set.
var DefaultVersion = "v0.1.0-dev"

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
	md := Metadata{Analyzer: analyzer, Version: v, Image: e.Image, Phase: "source", SubPhase: "code", Check: check,
		AnalyzedAt: now.UTC().Format(time.RFC3339), DurationMS: now.Sub(started).Milliseconds(), FilesScanned: len(files),
		Partial: r.Outcome.WrapperExit == 1, NoInput: r.NoInput}
	if r.Outcome.Warning != "" {
		md.Warnings = []string{r.Outcome.Warning}
	}
	enc := json.NewEncoder(w)
	return enc.Encode(Fragment{Repo: e.RepoNodeID, SHA: e.RepoSHA, ScannedFiles: files, Nodes: []any{}, Edges: []any{}, Metadata: md})
}
