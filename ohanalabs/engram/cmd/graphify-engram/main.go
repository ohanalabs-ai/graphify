// graphify-engram is the manifest entrypoint of the graphify image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	graphify-engram index   copy the tree to scratch, graphify extract --code-only, write $ENGRAM_OUT/code-graph.json
//
// Exit codes follow the contract: 0 full, 2 failed (stdout discarded).
// stderr (kept by the runner, never parsed) carries one "graphify-engram start" and one "graphify-engram end" line with
// the build identity, the tool version, the inputs and the result: enough to debug a run from its log alone.
package main

import (
	"context"
	"fmt"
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
	if revision != "" {
		wrapper.Revision = revision
	}
	if image != "" {
		wrapper.ImageRepo = image
	}
	if len(args) != 1 || args[0] != "index" {
		fmt.Fprintln(os.Stderr, "usage: graphify-engram index")
		return 2
	}
	e, err := wrapper.ReadEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "graphify-engram:", err)
		return 2
	}
	ctx := context.Background()
	wrapper.Runtime = runtime.Version() + "; " + wrapper.ToolVersion(ctx, e, wrapper.Exec{})
	started := time.Now()
	fmt.Fprintf(os.Stderr, "graphify-engram start: mode=index wrapper=%s revision=%s image=%s runtime=%q repo=%s sha=%s root=%s out=%s\n",
		wrapper.DefaultVersion, wrapper.Revision, wrapper.ImageRepo, wrapper.Runtime, e.RepoNodeID, e.RepoSHA, e.RepoRoot, e.Out)
	rc := index(ctx, e, started)
	fmt.Fprintf(os.Stderr, "graphify-engram end: mode=index exit=%d duration_ms=%d\n", rc, time.Since(started).Milliseconds())
	return rc
}

func index(ctx context.Context, e wrapper.Env, started time.Time) int {
	r, err := wrapper.Extract(ctx, e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "graphify-engram index:", err)
		return 2
	}
	fmt.Fprintf(os.Stderr, "graphify-engram index: no_input=%t files=%d nodes=%d edges=%d\n", r.NoInput, len(r.Files), r.Nodes, r.Edges)
	if r.Outcome.WrapperExit == 2 {
		fmt.Fprintln(os.Stderr, "graphify-engram index:", r.Outcome.Warning)
		return 2
	}
	if err := wrapper.WriteFragment(os.Stdout, e, "graphify-index", "graphify-code-graph", r, started, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "graphify-engram: write fragment:", err)
		return 2
	}
	return 0
}
