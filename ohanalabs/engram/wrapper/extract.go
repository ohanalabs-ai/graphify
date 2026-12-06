// Package wrapper is the OhanaLabs-only bridge between Rekorda's Substrate runner (analyzer contract engram-analyzer/v1)
// and the graphify CLI. Rekorda starts the manifest entrypoint (this wrapper), never the image's ENTRYPOINT, with cwd "/",
// a fresh env (no HOME/TMPDIR/XDG_CACHE_HOME) and a READ-ONLY checkout, and collects only declared paths under ENGRAM_OUT.
// graphify writes graphify-out/ inside the tree it reads, so the wrapper copies the tree to scratch first.
// Design: vionix-engram docs/design/reib20-code-intelligence-and-ripwire.md §3.1, §3.2 (M11), §4.3 (`graphify-index`).
package wrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Tool runs graphify and returns its combined output and exit code (-1 for a start failure or a signal).
type Tool interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) (out []byte, code int, err error)
}

// Exec is the real Tool. graphify's output is for humans: it goes to stderr, never to the contract's stdout.
type Exec struct{}

func (Exec) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&out, Stderr), Stderr
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return out.Bytes(), ee.ExitCode(), nil
	}
	return nil, -1, err
}

// Outcome is the contract-v1 result of one extract.
type Outcome struct {
	WrapperExit int // 0 full, 2 failed (graphify has no partial result: design §3.2 "Graphify != 0 -> 2")
	Warning     string
}

// Result is one extract run.
type Result struct {
	Outcome Outcome
	Files   []string // every file copied, relative and sorted (the fragment's scanned_files)
	NoInput bool
	Nodes   int
	Edges   int
	// Graph is graphify's graph.json, byte for byte: WriteFragment prints it as the fragment's nodes and edges (design 14.13).
	Graph []byte
}

// Extract copies the read-only tree to scratch (without .git and without a committed graphify-out/, which would make
// graphify skip or reuse a stale graph), runs `graphify extract <copy> --code-only --force` there, and moves
// graphify-out/graph.json to $ENGRAM_OUT/code-graph.json.
func Extract(ctx context.Context, e Env, t Tool) (Result, error) {
	if err := e.PrepareScratch(); err != nil {
		return Result{}, fmt.Errorf("scratch: %w", err)
	}
	tree := filepath.Join(e.Scratch(), "tree")
	files, err := copyTree(e.RepoRoot, tree)
	if err != nil {
		return Result{}, fmt.Errorf("copy %s: %w", e.RepoRoot, err)
	}
	if len(files) == 0 { // contract §2.1 "no input"
		return Result{NoInput: true}, nil
	}
	_, code, err := t.Run(ctx, e.Scratch(), e.ToolEnv(), "graphify", "extract", tree, "--code-only", "--force")
	if err != nil {
		return Result{}, fmt.Errorf("start graphify: %w", err)
	}
	res := Result{Files: files}
	if code != 0 {
		res.Outcome = Outcome{2, fmt.Sprintf("graphify extract failed (exit %d)", code)}
		return res, nil
	}
	b, err := os.ReadFile(filepath.Join(tree, "graphify-out", "graph.json"))
	if err != nil {
		res.Outcome = Outcome{2, "graphify exited 0 without graphify-out/graph.json"}
		return res, nil
	}
	var g struct {
		Nodes []json.RawMessage `json:"nodes"`
		Links []json.RawMessage `json:"links"`
	}
	if err := json.Unmarshal(b, &g); err != nil {
		res.Outcome = Outcome{2, "graph.json is not JSON: " + err.Error()}
		return res, nil
	}
	res.Nodes, res.Edges = len(g.Nodes), len(g.Links)
	res.Graph = b
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return res, err
	}
	return res, os.WriteFile(filepath.Join(e.Out, "code-graph.json"), b, 0o644)
}

// ToolVersion is the first line of `graphify --version` (capped), "" when it cannot be read: what actually ran.
func ToolVersion(ctx context.Context, e Env, t Tool) string {
	out, code, err := t.Run(ctx, "/", e.ToolEnv(), "graphify", "--version")
	if err != nil || code != 0 {
		return ""
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

// copyTree copies regular files from src to dst, skipping .git/ and graphify-out/ anywhere; symlinks are not followed.
func copyTree(src, dst string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if p != src && (d.Name() == ".git" || d.Name() == "graphify-out") {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(filepath.Join(dst, rel), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return out.Close()
	})
	sort.Strings(files)
	return files, err
}
