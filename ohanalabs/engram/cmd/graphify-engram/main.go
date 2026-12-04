// graphify-engram is the manifest entrypoint of the graphify image for Rekorda's Substrate runner (engram-analyzer/v1).
//
//	graphify-engram index   copy the tree to scratch, graphify extract --code-only, write $ENGRAM_OUT/code-graph.json
//
// Exit codes follow the contract: 0 full, 2 failed (stdout discarded).
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/ohanalabs-ai/graphify/ohanalabs/engram/wrapper"
)

var version = "" // -ldflags "-X main.version=<tag>"

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if version != "" {
		wrapper.DefaultVersion = version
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
	started := time.Now()
	r, err := wrapper.Extract(context.Background(), e, wrapper.Exec{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "graphify-engram index:", err)
		return 2
	}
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
