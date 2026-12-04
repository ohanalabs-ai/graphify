package wrapper

import (
	"errors"
	"os"
	"path/filepath"
)

// Env is the contract-v1 input a run gets (analyzer-contract-v1 §2): only these variables are read.
type Env struct {
	RepoNodeID string // REPO_NODE_ID, required: devsecops::repo::<host>/<org>/<repo>
	RepoSHA    string // REPO_SHA
	RepoRoot   string // REPO_ROOT, the read-only checkout (default /repo)
	Out        string // ENGRAM_OUT, the output root (default /out; relative values are ignored)
	Version    string // ANALYZER_VERSION
	Image      string // ANALYZER_IMAGE
}

// ErrNoRepoNodeID is the contract's fatal case: exit 2, no fragment.
var ErrNoRepoNodeID = errors.New("REPO_NODE_ID is required (devsecops::repo::<host>/<org>/<repo>)")

// ReadEnv reads Env from a getenv function (os.Getenv in main; a map in tests).
func ReadEnv(getenv func(string) string) (Env, error) {
	e := Env{RepoNodeID: getenv("REPO_NODE_ID"), RepoSHA: getenv("REPO_SHA"), RepoRoot: getenv("REPO_ROOT"),
		Out: getenv("ENGRAM_OUT"), Version: getenv("ANALYZER_VERSION"), Image: getenv("ANALYZER_IMAGE")}
	if e.RepoNodeID == "" {
		return e, ErrNoRepoNodeID
	}
	if e.RepoRoot == "" {
		e.RepoRoot = "/repo"
	}
	if e.Out == "" || !filepath.IsAbs(e.Out) {
		e.Out = "/out"
	}
	return e, nil
}

// Scratch is $ENGRAM_OUT/.scratch: HOME, TMPDIR and XDG_CACHE_HOME for graphify, and where the tree is copied (graphify writes graphify-out/ inside the tree it reads).
// It is never a declared `produces` path, so the runner does not collect it.
func (e Env) Scratch() string { return filepath.Join(e.Out, ".scratch") }

// ToolEnv is the whole environment graphify runs with: nothing inherited but PATH.
func (e Env) ToolEnv() []string {
	s := e.Scratch()
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	return []string{"PATH=" + path, "HOME=" + filepath.Join(s, "home"), "TMPDIR=" + filepath.Join(s, "tmp"),
		"XDG_CACHE_HOME=" + filepath.Join(s, "cache"), "LC_ALL=C"}
}

// PrepareScratch creates the scratch directories.
func (e Env) PrepareScratch() error {
	for _, d := range []string{"home", "tmp", "cache"} {
		if err := os.MkdirAll(filepath.Join(e.Scratch(), d), 0o700); err != nil {
			return err
		}
	}
	return nil
}
