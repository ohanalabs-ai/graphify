package wrapper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The query mode (vionix-engram reib20 design §14.7 G2, §14.8 J5; P7b-4b): one code_* G: step as ONE cold graphify call over the
// code-graph the index run produced, staged by the runner and named by CODE_GRAPH. The request is CODEINTEL_QUERY
// (api/codeintel/query-request.v1.json): exactly one graphify verb token, validated here as the schema does.
//
// graphify's verbs match LABELS ("Program.UpdateVote()"), not what an agent types ("UpdateVote"): `explain UpdateVote` exits 4 and
// `path Main UpdateVote` answers "no directed path". The wrapper holds the graph, so it resolves the symbol to its exact label first:
// one label -> use it; none or several -> a refused run naming the candidates, never a guess.
//
// The wrapper never interprets the answer (the facade parses and merges); it keeps graphify's stdout byte for byte and a deterministic
// run record.

// MaxQueryBytes is the CODEINTEL_QUERY cap (design §4.4: "at most 4 KiB").
const MaxQueryBytes = 4096

// MaxResultBytes caps graphify's stdout kept as query-result (the runner's MaxArtifactBytes default, 16 MiB).
const MaxResultBytes = 16 << 20

// MaxGraphBytes caps the staged code-graph (design J4: 32 MiB).
const MaxGraphBytes = 32 << 20

var (
	rowRe   = regexp.MustCompile(`^(S[12]|T[1-4]|I[1-3]|K[1-3]|H[1-3]|X[12]|E[12]|P)$`)
	tokenRe = regexp.MustCompile(`^--(gquery|gexplain|gaffected|gpath)=([^\x00-\x1f\x7f]+)$`)
)

// Query is CODEINTEL_QUERY, v1.
type Query struct {
	Row        string   `json:"row"`
	ArgvTokens []string `json:"argvTokens"`
	Limit      int      `json:"limit"`
	Depth      int      `json:"depth"`
	Budget     int      `json:"budget"`
}

// ErrBadQuery is every refusal of the request itself (the facade's `refused: bad-argument`).
var ErrBadQuery = errors.New("bad CODEINTEL_QUERY")

// Verb is the one graphify verb a request names and its arguments (the value after `=`; `--gpath` has two, split at the comma).
type Verb struct {
	Name string // query | explain | affected | path
	Args []string
}

// ParseQuery validates raw against query-request.v1.json and this mode's own rule: exactly one `--g<verb>=<value>` token.
func ParseQuery(raw string) (Query, Verb, error) {
	bad := func(f string, a ...any) (Query, Verb, error) {
		return Query{}, Verb{}, fmt.Errorf("%w: %s", ErrBadQuery, fmt.Sprintf(f, a...))
	}
	if raw == "" {
		return bad("CODEINTEL_QUERY is empty")
	}
	if len(raw) > MaxQueryBytes {
		return bad("%d bytes > %d", len(raw), MaxQueryBytes)
	}
	var present map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &present); err != nil {
		return bad("not a JSON object: %v", err)
	}
	for _, k := range []string{"row", "argvTokens", "limit", "depth", "budget"} {
		if _, ok := present[k]; !ok {
			return bad("missing %q", k)
		}
	}
	var q Query
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return bad("%v", err)
	}
	if !rowRe.MatchString(q.Row) {
		return bad("row %q", q.Row)
	}
	if q.Limit < 1 || q.Limit > 100 || q.Depth < 1 || q.Depth > 4 || q.Budget < 1 || q.Budget > 32000 {
		return bad("limit %d (1-100), depth %d (1-4), budget %d (1-32000)", q.Limit, q.Depth, q.Budget)
	}
	if len(q.ArgvTokens) != 1 {
		return bad("%d argvTokens, want exactly one --gquery/--gexplain/--gaffected/--gpath", len(q.ArgvTokens))
	}
	tok := q.ArgvTokens[0]
	if len(tok) > 560 {
		return bad("argvTokens[0]: %d bytes > 560", len(tok))
	}
	m := tokenRe.FindStringSubmatch(tok)
	if m == nil {
		return bad("argvTokens[0] %q is not --gquery|--gexplain|--gaffected|--gpath=<value>", tok)
	}
	v := Verb{Name: strings.TrimPrefix(m[1], "g")}
	if v.Name == "path" {
		a, b, ok := strings.Cut(m[2], ",")
		if !ok || a == "" || b == "" || strings.Contains(b, ",") {
			return bad("--gpath wants <from>,<to>")
		}
		v.Args = []string{a, b}
	} else {
		v.Args = []string{m[2]}
	}
	return q, v, nil
}

// Resolution is the outcome of looking a symbol up among the graph's labels.
type Resolution struct {
	Label      string   // the exact label when there is exactly one
	Candidates []string // every matching label (sorted, distinct) when there are several
}

// Resolve maps what an agent typed to graphify's labels: equal to a label, or `<sym>()`, or `<Owner>.<sym>()` / `<Owner>.<sym>`.
// A label that equals the symbol exactly always wins over a suffix match (a class `Program` is not `Main.Program`).
func Resolve(labels []string, sym string) Resolution {
	exact := map[string]bool{}
	suffix := map[string]bool{}
	for _, l := range labels {
		switch {
		case l == sym || l == sym+"()":
			exact[l] = true
		case strings.HasSuffix(l, "."+sym+"()") || strings.HasSuffix(l, "."+sym):
			suffix[l] = true
		}
	}
	pick := exact
	if len(pick) == 0 {
		pick = suffix
	}
	var all []string
	for l := range pick {
		all = append(all, l)
	}
	sort.Strings(all)
	if len(all) == 1 {
		return Resolution{Label: all[0]}
	}
	return Resolution{Candidates: all}
}

// graphLabels reads the node labels of a graph.json (nodes[].label).
func graphLabels(raw []byte) ([]string, error) {
	var g struct {
		Nodes []struct {
			Label string `json:"label"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, err
	}
	if g.Nodes == nil {
		return nil, errors.New("no nodes member")
	}
	out := make([]string, 0, len(g.Nodes))
	for _, n := range g.Nodes {
		out = append(out, n.Label)
	}
	return out, nil
}

// Run is query-run.json: what ran and what came back, deterministic (no time, host or absolute path).
type Run struct {
	Schema       string   `json:"schema"`
	Row          string   `json:"row"`
	ArgvTokens   []string `json:"argvTokens"`
	Limit        int      `json:"limit"`
	Depth        int      `json:"depth"`
	Budget       int      `json:"budget"`
	Snapshot     string   `json:"snapshot"` // always "tree": graphify reads the code-graph of the tree
	Revision     string   `json:"revision"`
	GraphifyExit int      `json:"graphifyExit"`
	WrapperExit  int      `json:"wrapperExit"`
	Effect       string   `json:"effect"` // claims | refused | failed
	Reason       string   `json:"reason,omitempty"`
	Resolved     []string `json:"resolved,omitempty"` // the exact labels the symbols resolved to (what graphify was asked)
	ResultFormat string   `json:"resultFormat"`       // always "text": graphify's verbs print text (§14.7 G1)
	ResultBytes  int      `json:"resultBytes"`
	ResultSHA256 string   `json:"resultSha256"`
}

// RunSchema is query-run.json's schema id.
const RunSchema = "ohanalabs.graphify-query-run.v1"

// QueryResult is one query run.
type QueryResult struct {
	Run     Run
	Outcome queryOutcome
}

// queryOutcome is what the run means for the contract: wrapper exit 0 full, 1 partial (refused: kept), 2 failed (discarded).
type queryOutcome struct {
	WrapperExit int
	Effect      string // claims | refused | failed
	Reason      string
}

// GraphFileName is the name graphify is given the staged code-graph under (it requires a .json suffix).
const GraphFileName = "code-graph.json"

// RunQuery resolves the symbols, runs `graphify <verb> <args> --graph $CODE_GRAPH` (argv elements, never a shell), and writes
// $ENGRAM_OUT/query-result (stdout, byte for byte) and query-run.json. A symbol that matches no label or several is a refused
// run (wrapper exit 1: the artifacts are kept, the reason is in query-run.json), not a failure.
func RunQuery(ctx context.Context, e Env, t Tool, q Query, v Verb, graphPath string) (QueryResult, error) {
	if err := e.PrepareScratch(); err != nil {
		return QueryResult{}, fmt.Errorf("scratch: %w", err)
	}
	fi, err := os.Stat(graphPath)
	if err != nil || !fi.Mode().IsRegular() {
		return QueryResult{}, errors.New("CODE_GRAPH does not name a staged code-graph file")
	}
	if fi.Size() > MaxGraphBytes {
		return QueryResult{}, fmt.Errorf("code-graph is %d bytes > %d", fi.Size(), MaxGraphBytes)
	}
	raw, err := os.ReadFile(graphPath)
	if err != nil {
		return QueryResult{}, err
	}
	labels, err := graphLabels(raw)
	if err != nil {
		return QueryResult{}, fmt.Errorf("code-graph is not a graph.json: %w", err)
	}
	run := Run{Schema: RunSchema, Row: q.Row, ArgvTokens: q.ArgvTokens, Limit: q.Limit, Depth: q.Depth, Budget: q.Budget,
		Snapshot: "tree", Revision: e.RepoSHA, ResultFormat: "text"}
	// graphify refuses a graph file that is not named *.json, and the runner stages the input as .../<producer>/code-graph (no
	// extension): query a copy named code-graph.json in the scratch dir (live 2026-12-06: exit 2 in 1.4 s, "graph file must be a .json
	// file"). The name also keeps the result's header the same whatever path the runner staged the input at.
	graphDir := filepath.Join(e.Scratch(), "graph")
	if err := os.MkdirAll(graphDir, 0o700); err != nil {
		return QueryResult{}, fmt.Errorf("scratch: %w", err)
	}
	graphPath = filepath.Join(graphDir, GraphFileName)
	if err := os.WriteFile(graphPath, raw, 0o600); err != nil {
		return QueryResult{}, fmt.Errorf("scratch: %w", err)
	}
	args := append([]string(nil), v.Args...)
	var refusal string
	if v.Name != "query" { // the question is free text; a symbol is resolved to its label
		for i, sym := range args {
			r := Resolve(labels, sym)
			switch {
			case r.Label != "":
				args[i] = r.Label
				run.Resolved = append(run.Resolved, r.Label)
			case len(r.Candidates) == 0:
				refusal = fmt.Sprintf("no node is labelled %q", sym)
			default:
				refusal = fmt.Sprintf("%q is ambiguous: %s", sym, candidates(r.Candidates))
			}
			if refusal != "" {
				break
			}
		}
	}
	var stdout []byte
	out := queryOutcome{0, "claims", ""}
	if refusal != "" {
		out = queryOutcome{1, "refused", refusal}
		run.Reason, run.Effect, run.GraphifyExit = refusal, out.Effect, -1
	} else {
		// graphify prints the graph's path relative to its cwd in the result's header: run from the graph's own directory so
		// the bytes do not depend on where the runner staged it (the same query is the same bytes on any execution)
		argv := append(append([]string{v.Name}, args...), "--graph", filepath.Base(graphPath))
		var code int
		stdout, code, err = t.Run(ctx, filepath.Dir(graphPath), e.ToolEnv(), "graphify", argv...)
		if err != nil {
			return QueryResult{}, fmt.Errorf("start graphify: %w", err)
		}
		run.GraphifyExit = code
		switch code {
		case 0:
		case 4: // graphify's own "no exact match": still a refusal of this request, kept as a partial run so the reason survives
			run.Reason = firstLine(stdout)
			out = queryOutcome{1, "refused", run.Reason}
		default:
			out = queryOutcome{2, "failed", fmt.Sprintf("graphify %s failed (exit %d)", v.Name, code)}
		}
		run.Effect = out.Effect
		if len(stdout) > MaxResultBytes {
			out = queryOutcome{2, "failed", fmt.Sprintf("graphify output %d bytes > %d", len(stdout), MaxResultBytes)}
			run.Effect = out.Effect
		}
	}
	sum := sha256.Sum256(stdout)
	run.ResultBytes, run.ResultSHA256, run.WrapperExit = len(stdout), hex.EncodeToString(sum[:]), out.WrapperExit
	if err := os.MkdirAll(e.Out, 0o755); err != nil {
		return QueryResult{}, err
	}
	b, _ := json.MarshalIndent(run, "", "  ")
	if err := os.WriteFile(filepath.Join(e.Out, "query-run.json"), append(b, '\n'), 0o644); err != nil {
		return QueryResult{}, err
	}
	if out.WrapperExit != 2 {
		if err := os.WriteFile(filepath.Join(e.Out, "query-result"), stdout, 0o644); err != nil {
			return QueryResult{}, err
		}
	}
	return QueryResult{Run: run, Outcome: out}, nil
}

func candidates(c []string) string {
	if len(c) > 5 {
		return strings.Join(c[:5], ", ") + fmt.Sprintf(" and %d more", len(c)-5)
	}
	return strings.Join(c, ", ")
}

func firstLine(b []byte) string {
	l := strings.TrimSpace(strings.SplitN(strings.TrimSpace(string(b)), "\n", 2)[0])
	if len(l) > 300 {
		l = l[:300]
	}
	return l
}
