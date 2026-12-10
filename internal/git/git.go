// Package git wraps the git plumbing commands wt shells out to.
package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// MainDir resolves the main checkout root, even when the current directory
// is inside a linked worktree. It shells out to
// `git rev-parse --git-common-dir` and returns the parent of that dir.
func MainDir() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository")
	}
	common := strings.TrimSpace(string(out))
	if !filepath.IsAbs(common) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		common = filepath.Join(wd, common)
	}
	return filepath.Dir(common), nil
}

// DefaultBranch returns the short name of origin's default branch (e.g.
// "main"), resolved from the local origin/HEAD symref. Returns "" if the
// symref simply isn't set (the common, benign case). err is non-nil only
// for an unexpected failure (e.g. git missing, repo corruption) — distinct
// from "not set" so callers can tell the two apart.
func DefaultBranch(mainDir string) (name string, err error) {
	cmd := exec.Command("git", "-C", mainDir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			// --quiet: exit code 1 means the symref is unset, not an error.
			return "", nil
		}
		return "", fmt.Errorf("git symbolic-ref: %w", err)
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "origin/"), nil
}

// Fetch runs `git fetch origin` in mainDir.
func Fetch(mainDir string) error {
	cmd := exec.Command("git", "-C", mainDir, "fetch", "origin", "--quiet")
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// RefExists reports whether ref resolves to a valid object in mainDir.
func RefExists(mainDir, ref string) bool {
	return exec.Command("git", "-C", mainDir, "rev-parse", "--verify", "--quiet", ref).Run() == nil
}

// WorktreeAdd runs `git worktree add <dir> -b <branch> <baseRef>` in mainDir.
func WorktreeAdd(mainDir, dir, branch, baseRef string) error {
	cmd := exec.Command("git", "-C", mainDir, "worktree", "add", "-b", branch, "--", dir, baseRef)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// DetachedBranch is the sentinel Worktree.Branch value for a worktree
// checked out at a detached HEAD (no branch).
const DetachedBranch = "(detached)"

// Worktree is one entry from `git worktree list`: its checkout path and the
// branch checked out there (DetachedBranch if none).
type Worktree struct {
	Path   string
	Branch string
}

// WorktreeList returns all worktrees registered against mainDir (the main
// checkout included), parsed from `git worktree list --porcelain`.
func WorktreeList(mainDir string) ([]Worktree, error) {
	out, err := exec.Command("git", "-C", mainDir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w", err)
	}

	var (
		entries []Worktree
		path    string
		branch  string
	)
	flush := func() {
		if path != "" {
			entries = append(entries, Worktree{Path: path, Branch: branch})
		}
		path, branch = "", ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch "):
			branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case strings.HasPrefix(line, "detached"):
			branch = DetachedBranch
		case line == "":
			flush()
		}
	}
	flush()

	return entries, nil
}

// WorktreeRemove runs `git worktree remove <dir>` in mainDir. With force it
// also discards modified and untracked files. Git's output is returned in
// the error rather than printed.
func WorktreeRemove(mainDir, dir string, force bool) error {
	args := []string{"-C", mainDir, "worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	return run(exec.Command("git", append(args, "--", dir)...))
}

// WorktreePrune runs `git worktree prune` in mainDir. Git's output is
// returned in the error rather than printed.
func WorktreePrune(mainDir string) error {
	return run(exec.Command("git", "-C", mainDir, "worktree", "prune"))
}

// IgnoredFiles returns paths mainDir's gitignore rules ignore, relative to
// mainDir — from `git status --porcelain --ignored --untracked-files=all`.
// A directory that's entirely ignored is returned as one entry (its
// trailing slash stripped), not walked file by file.
func IgnoredFiles(mainDir string) ([]string, error) {
	out, err := exec.Command("git", "-C", mainDir, "status", "--porcelain", "--ignored", "--untracked-files=all").Output()
	if err != nil {
		return nil, fmt.Errorf("git status --ignored: %w", err)
	}

	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if path, ok := strings.CutPrefix(line, "!! "); ok {
			files = append(files, strings.TrimSuffix(path, "/"))
		}
	}
	return files, nil
}

// BranchDelete runs `git branch -d <branch>` in mainDir — or, with force,
// `git branch -D`, which deletes it even if it isn't fully merged. Git's
// output is returned in the error rather than printed.
func BranchDelete(mainDir, branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	return run(exec.Command("git", "-C", mainDir, "branch", flag, "--", branch))
}

// StatusLines returns the `git status --porcelain` lines for the checkout at
// dir: one per modified or untracked path. Empty means a clean tree.
func StatusLines(dir string) ([]string, error) {
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	return splitLines(string(out)), nil
}

// UnpushedCommits returns the one-line summaries of commits reachable from
// HEAD in dir but from no remote-tracking branch — work that would be lost
// with the worktree's branch. Commits whose content is nonetheless already
// upstream are left out, because their hashes changed but nothing is lost:
//
//   - a commit whose patch appears in the branch's upstream or in
//     defaultRef (e.g. "origin/main"), as after a rebase, amend or
//     cherry-pick (matched by `git cherry`, i.e. by patch-id, not hash);
//   - the whole branch, if its combined diff appears as a single commit in
//     defaultRef, as after a squash merge.
//
// defaultRef may be "" or unresolvable, in which case only the upstream
// (if any) is compared.
func UnpushedCommits(dir, defaultRef string) ([]string, error) {
	out, err := exec.Command("git", "-C", dir, "log", "--format=%H %h %s", "HEAD", "--not", "--remotes").Output()
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	commits := splitLines(string(out))
	if len(commits) == 0 {
		return nil, nil
	}

	var bases []string
	if up, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}").Output(); err == nil {
		bases = append(bases, strings.TrimSpace(string(up)))
	}
	if defaultRef != "" && RefExists(dir, defaultRef) {
		bases = append(bases, defaultRef)
	}

	// Drop commits whose patch is already in a base.
	present := make(map[string]bool)
	for _, base := range bases {
		out, err := exec.Command("git", "-C", dir, "cherry", base, "HEAD").Output()
		if err != nil {
			continue // a base we can't compare against just filters nothing
		}
		for _, line := range splitLines(string(out)) {
			if hash, ok := strings.CutPrefix(line, "- "); ok {
				present[hash] = true
			}
		}
	}
	var remaining []string
	for _, c := range commits {
		hash, _, _ := strings.Cut(c, " ")
		if !present[hash] {
			remaining = append(remaining, c)
		}
	}

	if len(remaining) > 0 && defaultRef != "" && squashMerged(dir, defaultRef) {
		remaining = nil
	}

	// Strip the full hash we only needed for matching.
	for i, c := range remaining {
		_, rest, _ := strings.Cut(c, " ")
		remaining[i] = rest
	}
	return remaining, nil
}

// squashMerged reports whether the combined changes of HEAD since its fork
// point from defaultRef exist as one commit in defaultRef. It builds a
// throwaway commit holding HEAD's tree on top of the merge base (never
// referenced, so it's just garbage for gc) and asks `git cherry` whether
// defaultRef has an equivalent patch.
func squashMerged(dir, defaultRef string) bool {
	out, err := exec.Command("git", "-C", dir, "merge-base", defaultRef, "HEAD").Output()
	if err != nil {
		return false
	}
	base := strings.TrimSpace(string(out))

	cmd := exec.Command("git", "-C", dir, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "wt squash check")
	// commit-tree needs an identity; don't depend on the user having one.
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=wt", "GIT_AUTHOR_EMAIL=wt@localhost",
		"GIT_COMMITTER_NAME=wt", "GIT_COMMITTER_EMAIL=wt@localhost")
	out, err = cmd.Output()
	if err != nil {
		return false
	}
	squash := strings.TrimSpace(string(out))

	out, err = exec.Command("git", "-C", dir, "cherry", defaultRef, squash).Output()
	if err != nil {
		return false
	}
	return strings.HasPrefix(string(out), "- ")
}

// DiffStat returns `git diff HEAD --stat` for dir: a per-file summary of
// tracked changes, staged and unstaged. Empty if there are none.
func DiffStat(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "diff", "HEAD", "--stat").Output()
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// run runs cmd quietly, so it can't scribble over a progress spinner. On
// failure, the first line of git's output becomes the error message, minus
// its "error:"/"fatal:" prefix — e.g. "the branch 'x' is not fully merged".
// The rest is advice (with or without a "hint:" prefix, depending on the
// git version) that callers phrase themselves.
func run(cmd *exec.Cmd) error {
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	for _, l := range splitLines(string(out)) {
		l = strings.TrimPrefix(l, "error: ")
		l = strings.TrimPrefix(l, "fatal: ")
		if l = strings.TrimSpace(l); l != "" {
			return fmt.Errorf("%s", l)
		}
	}
	return err
}

func splitLines(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
