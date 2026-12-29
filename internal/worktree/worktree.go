// Package worktree gives a worker its own copy of the project: a git worktree on
// a snapshot of the caller's folder, uncommitted changes included. The caller's
// folder, index and branch are never touched; the result comes back as a patch.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
)

const finishTimeout = 2 * time.Minute

type Worktree struct {
	Repo   string // root of the caller's checkout
	Path   string // root of the copy
	Dir    string // folder of the copy that matches the caller's workspace
	Branch string
	Base   string // snapshot commit the worker started from
	patch  string
}

// cleanEnv drops the variables that would point git at another repository, which
// are set when the caller itself runs inside a git hook.
func cleanEnv(extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY":
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func run(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.longpaths=true"}, args...)...)
	cmd.Env = cleanEnv(env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", args[0], msg)
	}
	return out.Bytes(), nil
}

func line(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := run(ctx, dir, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// Check reports whether workspace can have a worktree.
func Check(ctx context.Context, workspace string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("--worktree precisa do git instalado")
	}
	if _, err := line(ctx, workspace, "rev-parse", "--show-toplevel"); err != nil {
		return fmt.Errorf("--worktree precisa que %q esteja num repositório git: %w", workspace, err)
	}
	if _, err := line(ctx, workspace, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return fmt.Errorf("--worktree precisa de pelo menos um commit em %q", workspace)
	}
	return nil
}

// Create makes the copy under baseDir/worktrees.
func Create(ctx context.Context, workspace, baseDir, name string) (*Worktree, error) {
	if err := Check(ctx, workspace); err != nil {
		return nil, err
	}
	repo, err := line(ctx, workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	prefix, err := line(ctx, workspace, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	base, err := snapshot(ctx, repo)
	if err != nil {
		return nil, err
	}

	dir := filepath.Join(baseDir, "worktrees")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	name = clean(name)
	unique := name
	for i := 2; ; i++ { // an earlier attempt with this name may still hold work
		_, statErr := os.Lstat(filepath.Join(dir, unique))
		_, refErr := line(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/simple-orchestrator/"+unique)
		if os.IsNotExist(statErr) && refErr != nil {
			break
		}
		unique = fmt.Sprintf("%s-%d", name, i)
	}
	w := &Worktree{
		Repo:   filepath.FromSlash(repo),
		Path:   filepath.Join(dir, unique),
		Branch: "simple-orchestrator/" + unique,
		Base:   base,
		patch:  filepath.Join(dir, unique+".patch"),
	}
	w.Dir = filepath.Join(w.Path, filepath.FromSlash(prefix))
	// Checkout hooks belong to the user's own checkouts, not to this copy.
	if _, err := run(ctx, repo, nil, "-c", "core.hooksPath="+filepath.Join(dir, "no-hooks"),
		"worktree", "add", "--quiet", "-b", w.Branch, w.Path, base); err != nil {
		w.remove(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("não foi possível criar o worktree: %w", err)
	}
	if err := os.MkdirAll(w.Dir, 0o755); err != nil { // workspace holding only ignored files
		return nil, err
	}
	return w, nil
}

// snapshot returns a commit with the current files of the checkout, or HEAD when
// nothing is pending.
func snapshot(ctx context.Context, repo string) (string, error) {
	head, err := line(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	tree, err := currentTree(ctx, repo)
	if err != nil {
		return "", err
	}
	if headTree, err := line(ctx, repo, "rev-parse", "HEAD^{tree}"); err == nil && headTree == tree {
		return head, nil
	}
	const who, mail = "Simple Orchestrator", "simple-orchestrator@localhost"
	out, err := run(ctx, repo, []string{
		"GIT_AUTHOR_NAME=" + who, "GIT_AUTHOR_EMAIL=" + mail,
		"GIT_COMMITTER_NAME=" + who, "GIT_COMMITTER_EMAIL=" + mail,
	}, "commit-tree", tree, "-p", head, "-m", "Snapshot before delegation")
	return strings.TrimSpace(string(out)), err
}

// currentTree writes the files of a checkout as a tree, through a temporary copy
// of the index so the real one keeps what the user staged.
func currentTree(ctx context.Context, checkout string) (string, error) {
	index, err := line(ctx, checkout, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp("", "so-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmp := filepath.Join(tmpDir, "index")
	if data, err := os.ReadFile(index); err == nil {
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return "", err
		}
	}
	env := []string{"GIT_INDEX_FILE=" + tmp}
	if _, err := run(ctx, checkout, env, "add", "-A"); err != nil {
		return "", err
	}
	out, err := run(ctx, checkout, env, "write-tree")
	return strings.TrimSpace(string(out)), err
}

// Finish describes what the worker changed and saves it as a patch. An unchanged
// copy is removed when remove is set; otherwise a CLI window may still use it.
func (w *Worktree) Finish(ctx context.Context, remove bool) *protocol.Worktree {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	res := &protocol.Worktree{Repo: w.Repo, Path: w.Path, Branch: w.Branch, Base: w.Base}
	fail := func(err error) *protocol.Worktree {
		res.Error = "não foi possível reunir as mudanças; confira a pasta do worktree: " + err.Error()
		return res
	}
	tree, err := currentTree(ctx, w.Path)
	if err != nil {
		return fail(err)
	}
	diff := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}
	patch, err := run(ctx, w.Path, nil, append(diff, "--binary", "--src-prefix=a/", "--dst-prefix=b/", w.Base, tree)...)
	if err != nil {
		return fail(err)
	}
	if len(patch) == 0 {
		if remove && w.remove(ctx) {
			res.Path, res.Branch = "", ""
		}
		return res
	}
	res.Changed = true
	if out, err := run(ctx, w.Path, nil, append(diff, "--shortstat", w.Base, tree)...); err == nil {
		res.DiffStat = strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(w.patch, patch, 0o644); err != nil {
		return fail(err)
	}
	res.PatchFile = w.patch
	return res
}

func (w *Worktree) remove(ctx context.Context) bool {
	_, err := run(ctx, w.Repo, nil, "worktree", "remove", "--force", w.Path)
	if err != nil {
		return false
	}
	_, _ = run(ctx, w.Repo, nil, "branch", "-D", w.Branch)
	return true
}

func clean(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '_'
	}, name)
}
