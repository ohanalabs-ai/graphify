// graphify-engram is the manifest entrypoint of the graphify image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	graphify-engram index   copy the tree to scratch, graphify extract --code-only, write $ENGRAM_OUT/code-graph.json
//	graphify-engram query   one code_* G: step: CODEINTEL_QUERY names one graphify verb; CODE_GRAPH is the staged code-graph;
//	                        writes $ENGRAM_OUT/query-result and query-run.json (design §14.7 G2, §14.8 J5)
//
// Exit codes follow the contract: 0 full, 2 failed (stdout discarded).
// stderr (kept by the runner, never parsed) carries one "graphify-engram start" and one "graphify-engram end" line with
// the build identity, the tool version, the inputs and the result: enough to debug a run from its log alone.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/ohanalabs-ai/graphify/ohanalabs/engram/wrapper"
)

// set with -ldflags "-X main.revision=<commit> -X main.image=<repository>" (ohanalabs/docker/graphify.Dockerfile)
var (
	revision = ""
	image    = ""
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	diag := wrapper.NewDiag()
	wrapper.Stderr = io.MultiWriter(os.Stderr, diag)
	if revision != "" {
		wrapper.Revision = revision
	}
	if image != "" {
		wrapper.ImageRepo = image
	}
	if len(args) != 1 || (args[0] != "index" && args[0] != "query") {
		fmt.Fprintln(wrapper.Stderr, "usage: graphify-engram index|query")
		return 2
	}
	e, err := wrapper.ReadEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram:", err)
		return 2
	}
	ctx := context.Background()
	wrapper.Runtime = runtime.Version() + "; " + wrapper.ToolVersion(ctx, e, wrapper.Exec{})
	started := time.Now()
	mode := args[0]
	fmt.Fprintf(wrapper.Stderr, "graphify-engram start: mode=%s wrapper=%s revision=%s image=%s runtime=%q repo=%s sha=%s root=%s out=%s\n",
		mode, wrapper.DefaultVersion, wrapper.Revision, wrapper.ImageRepo, wrapper.Runtime, e.RepoNodeID, e.RepoSHA, e.RepoRoot, e.Out)
	var rc int
	if mode == "query" {
		rc = query(ctx, e, os.Getenv("CODEINTEL_QUERY"), os.Getenv("CODE_GRAPH"))
	} else {
		rc = index(ctx, e, started)
	}
	fmt.Fprintf(wrapper.Stderr, "graphify-engram end: mode=%s exit=%d duration_ms=%d\n", mode, rc, time.Since(started).Milliseconds())
	// diagnostics.txt on EVERY run (owner 2026-12-04: keep the stderr tail of code-intelligence runs; the runner never does)
	if err := diag.WriteFile(e); err != nil {
		fmt.Fprintln(os.Stderr, "graphify-engram: write diagnostics.txt:", err)
	}
	return rc
}

func index(ctx context.Context, e wrapper.Env, started time.Time) int {
	r, err := wrapper.Extract(ctx, e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram index:", err)
		return 2
	}
	fmt.Fprintf(wrapper.Stderr, "graphify-engram index: no_input=%t files=%d nodes=%d edges=%d\n", r.NoInput, len(r.Files), r.Nodes, r.Edges)
	if r.Outcome.WrapperExit == 2 {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram index:", r.Outcome.Warning)
		return 2
	}
	if err := wrapper.WriteFragment(os.Stdout, e, "graphify-index", "graphify-code-graph", r, started, time.Now()); err != nil {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram: write fragment:", err)
		return 2
	}
	return 0
}

// query runs one G: step. Exit 0 = claims, 1 = refused (kept: the reason is in query-run.json), 2 = failed (nothing kept).
func query(ctx context.Context, e wrapper.Env, raw, graph string) int {
	q, v, err := wrapper.ParseQuery(raw)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram query:", err)
		return 2
	}
	if graph == "" {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram query: CODE_GRAPH is not set (the staged code-graph)")
		return 2
	}
	r, err := wrapper.RunQuery(ctx, e, wrapper.Exec{}, q, v, graph)
	if err != nil {
		fmt.Fprintln(wrapper.Stderr, "graphify-engram query:", err)
		return 2
	}
	fmt.Fprintf(wrapper.Stderr, "graphify-engram query: graphify_exit=%d effect=%s resolved=%q result=%dB sha256=%s reason=%q\n",
		r.Run.GraphifyExit, r.Run.Effect, r.Run.Resolved, r.Run.ResultBytes, r.Run.ResultSHA256, r.Run.Reason)
	return r.Outcome.WrapperExit
}
