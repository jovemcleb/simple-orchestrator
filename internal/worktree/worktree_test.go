package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = cleanEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// newRepo has a committed file, a modified one, an untracked one and an ignored one.
func newRepo(t *testing.T, autocrlf string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "meu projeto")
	write(t, filepath.Join(repo, "app", "main.txt"), "um\ndois\n")
	write(t, filepath.Join(repo, ".gitignore"), "segredo.env\n")
	git(t, repo, "init", "-q")
	git(t, repo, "config", "user.name", "Teste")
	git(t, repo, "config", "user.email", "teste@example.com")
	git(t, repo, "config", "core.autocrlf", autocrlf)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "inicio")
	eol := "\n"
	if autocrlf == "true" {
		eol = "\r\n"
	}
	write(t, filepath.Join(repo, "app", "main.txt"), "um"+eol+"dois"+eol+"nao commitado"+eol)
	write(t, filepath.Join(repo, "novo.txt"), "arquivo novo"+eol)
	write(t, filepath.Join(repo, "segredo.env"), "x")
	return repo
}

func TestWorktree_IsolatesAndReturnsAPatch(t *testing.T) {
	for _, autocrlf := range []string{"false", "true"} {
		t.Run("autocrlf="+autocrlf, func(t *testing.T) {
			t.Parallel()
			ctx, repo, base := context.Background(), newRepo(t, autocrlf), t.TempDir()
			before := git(t, repo, "status", "--porcelain")

			w, err := Create(ctx, filepath.Join(repo, "app"), base, "run-1-task-1")
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Base(w.Dir) != "app" {
				t.Fatalf("the worker should start in the same subfolder, got %s", w.Dir)
			}
			if got := read(t, filepath.Join(w.Dir, "main.txt")); got != "um\ndois\nnao commitado\n" {
				t.Fatalf("uncommitted change missing: %q", got)
			}
			if got := read(t, filepath.Join(w.Path, "novo.txt")); got != "arquivo novo\n" {
				t.Fatalf("untracked file missing: %q", got)
			}
			if _, err := os.Stat(filepath.Join(w.Path, "segredo.env")); !os.IsNotExist(err) {
				t.Fatal("ignored file was copied")
			}

			// One change committed by the worker, one left uncommitted, one new file.
			write(t, filepath.Join(w.Dir, "main.txt"), "um\nDOIS\nnao commitado\n")
			git(t, w.Path, "-c", "user.name=w", "-c", "user.email=w@example.com", "commit", "-qam", "worker")
			write(t, filepath.Join(w.Path, "novo.txt"), "editado\n")
			write(t, filepath.Join(w.Path, "criado.txt"), "criado\n")
			res := w.Finish(ctx, false)
			if res.Error != "" || !res.Changed || !strings.Contains(res.DiffStat, "3 files") {
				t.Fatalf("result = %+v", res)
			}

			// The original folder is untouched until the patch is applied to it.
			if got := git(t, repo, "status", "--porcelain"); got != before {
				t.Fatalf("original changed:\n%s\nwant\n%s", got, before)
			}
			git(t, repo, "apply", res.PatchFile)
			for file, want := range map[string]string{"app/main.txt": "um\nDOIS\nnao commitado\n", "novo.txt": "editado\n", "criado.txt": "criado\n"} {
				if got := read(t, filepath.Join(repo, filepath.FromSlash(file))); got != want {
					t.Errorf("%s = %q, want %q", file, got, want)
				}
			}
		})
	}
}

func TestWorktree_RemovesItselfOnlyWhenUnchangedAndUnused(t *testing.T) {
	t.Parallel()
	ctx, repo, base := context.Background(), newRepo(t, "false"), t.TempDir()
	for _, tc := range []struct {
		name   string
		remove bool
	}{{"in use", false}, {"unused", true}} {
		w, err := Create(ctx, repo, base, "same-name")
		if err != nil {
			t.Fatal(err)
		}
		res := w.Finish(ctx, tc.remove)
		if res.Changed || res.PatchFile != "" || res.Error != "" {
			t.Fatalf("%s: %+v", tc.name, res)
		}
		_, err = os.Stat(w.Path)
		if gone := os.IsNotExist(err); gone != tc.remove || (res.Path == "") != tc.remove {
			t.Fatalf("%s: gone=%v result=%+v", tc.name, gone, res)
		}
		if tc.remove && git(t, repo, "branch", "--list", w.Branch) != "" {
			t.Fatal("branch left behind")
		}
	}
}

func TestCheck_ExplainsWhyThereIsNoWorktree(t *testing.T) {
	t.Parallel()
	plain := t.TempDir()
	if err := Check(context.Background(), plain); err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("plain folder: %v", err)
	}
	empty := t.TempDir()
	git(t, empty, "init", "-q")
	if err := Check(context.Background(), empty); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Fatalf("repo without commits: %v", err)
	}
}
