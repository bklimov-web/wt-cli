// Package worktree orchestrates creating a new git worktree: resolving
// paths from config templates, branching from origin's default branch,
// copying env files, and installing dependencies.
package worktree

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/bklimov-web/wt-cli/internal/config"
	"github.com/bklimov-web/wt-cli/internal/editor"
	"github.com/bklimov-web/wt-cli/internal/git"
	"github.com/bklimov-web/wt-cli/internal/installer"
	"github.com/bklimov-web/wt-cli/internal/picker"
	"github.com/bklimov-web/wt-cli/internal/progress"
)

// Dir resolves the base directory (parent of all worktrees for this repo)
// from cfg.WorktreeDir, substituting {repo} and resolving it relative to
// mainDir.
func Dir(cfg config.Config, mainDir string) string {
	repo := filepath.Base(mainDir)
	template := strings.ReplaceAll(cfg.WorktreeDir, "{repo}", repo)
	return filepath.Clean(filepath.Join(mainDir, template))
}

// Branch substitutes {name} into cfg.BranchPattern.
func Branch(cfg config.Config, name string) string {
	return strings.ReplaceAll(cfg.BranchPattern, "{name}", name)
}

// Path returns the worktree path for name — or, if name is empty, prompts
// the user to pick one via an interactive picker (the main checkout is
// offered as an option, labeled "(main)"). It doesn't check the path exists.
func Path(cfg config.Config, mainDir, name string) (string, error) {
	if name != "" {
		return filepath.Join(Dir(cfg, mainDir), name), nil
	}

	entries, err := git.WorktreeList(mainDir)
	if err != nil {
		return "", err
	}
	target, err := picker.SelectWorktree("get the path of", entries, mainDir)
	if err != nil {
		return "", err
	}
	return target.Path, nil
}

// New creates a worktree named name (branch defaults to cfg.BranchPattern
// with name substituted if branch is empty), branching from origin's
// default branch. It copies configured env files, runs the install
// command unless disabled, and opens the editor unless disabled. Status
// messages are written to w. It returns the created worktree's path.
func New(cfg config.Config, mainDir, name, branch string, w io.Writer) (string, error) {
	dir := filepath.Join(Dir(cfg, mainDir), name)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("%s already exists", dir)
	}

	if branch == "" {
		branch = Branch(cfg, name)
	}

	def, err := git.DefaultBranch(mainDir)
	if err != nil {
		fmt.Fprintf(w, "wt: WARNING could not resolve default branch: %v\n", err)
	}
	if def == "" {
		def = "master"
	}

	fmt.Fprintln(w, "wt: fetching origin...")
	if err := git.Fetch(mainDir); err != nil {
		fmt.Fprintf(w, "wt: WARNING fetch failed (%v) — branching from your local origin/%s\n", err, def)
	}

	baseRef := "origin/" + def
	if !git.RefExists(mainDir, baseRef) {
		return "", fmt.Errorf("no ref %s — is the remote set up?", baseRef)
	}

	if err := git.WorktreeAdd(mainDir, dir, branch, baseRef); err != nil {
		return "", err
	}

	for _, f := range cfg.EnvFiles {
		src := filepath.Join(mainDir, f)
		info, err := os.Stat(src)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return dir, fmt.Errorf("reading %s: %w", f, err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), data, info.Mode().Perm()); err != nil {
			return dir, fmt.Errorf("copying %s: %w", f, err)
		}
		fmt.Fprintf(w, "wt: copied %s\n", f)
	}

	if !cfg.NoInstall {
		if err := installer.Install(dir, cfg.InstallCommands); err != nil {
			fmt.Fprintf(w, "wt: WARNING install failed: %v\n", err)
		}
	}

	fmt.Fprintf(w, "\nwt: %s  ->  %s\n", branch, dir)

	if !cfg.NoCode {
		if err := editor.Open(cfg.Editor, dir); err != nil {
			fmt.Fprintf(w, "wt: WARNING could not open editor: %v\n", err)
		}
	}

	return dir, nil
}

// List prints every worktree registered against mainDir (the main checkout
// included) as a two-column, alignment-padded table: branch first, path
// second.
func List(mainDir string, w io.Writer) error {
	entries, err := git.WorktreeList(mainDir)
	if err != nil {
		return err
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BRANCH\tPATH")
	for _, e := range entries {
		fmt.Fprintf(tw, "%s\t%s\n", e.Branch, e.Path)
	}
	return tw.Flush()
}

// Remove deletes the worktree named name — or, if name is empty, prompts
// the user to pick one via an interactive picker (the main checkout is
// never offered) — asks for confirmation, then removes the worktree and
// deletes its branch. If the worktree has uncommitted changes or unpushed
// commits, they're listed first and the user chooses whether to inspect,
// open it in the editor, force-delete, or cancel; force skips that check
// and discards them. Status messages are written to w.
//
// The branch is deleted with `git branch -D` once that check has run (it
// came back clean, or the user chose to force-delete), since nothing it
// holds is lost or the user agreed to lose it. Under force the check never
// ran, so the safe `git branch -d` is tried first and, if git refuses, the
// user is asked whether to delete the branch anyway.
func Remove(cfg config.Config, mainDir, name string, force bool, w io.Writer) error {
	entries, err := git.WorktreeList(mainDir)
	if err != nil {
		return err
	}

	var target git.Worktree
	if name == "" {
		var candidates []git.Worktree
		for _, e := range entries {
			if e.Path != mainDir {
				candidates = append(candidates, e)
			}
		}
		target, err = picker.SelectWorktree("remove", candidates, mainDir)
		if err != nil {
			return err
		}
		name = filepath.Base(target.Path)
	} else {
		dir := filepath.Join(Dir(cfg, mainDir), name)
		found := false
		for _, e := range entries {
			if e.Path == dir {
				target = e
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s is not a registered worktree", dir)
		}
	}

	// branchSafe: the unsaved-work check has cleared deleting the branch.
	branchSafe := false
	if !force {
		dirty, err := reviewUnsaved(cfg, mainDir, target, name, w)
		if err != nil {
			return err
		}
		switch dirty {
		case reviewCancel:
			fmt.Fprintln(w, "wt: aborted")
			return nil
		case reviewForce:
			force = true
			branchSafe = true
		default: // reviewClean: nothing at risk, plain confirmation
			branchSafe = true
			ok, err := picker.Confirm(fmt.Sprintf("Remove worktree %q (branch %s)?", name, target.Branch))
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(w, "wt: aborted")
				return nil
			}
		}
	}

	if err := progress.Run(w, "deleting files of "+name, func() error {
		return git.WorktreeRemove(mainDir, target.Path, force)
	}); err != nil {
		return err
	}
	if target.Branch != "" && target.Branch != git.DetachedBranch {
		deleteBranch(mainDir, target.Branch, branchSafe, w)
	}
	if err := progress.Run(w, "pruning worktree metadata", func() error {
		return git.WorktreePrune(mainDir)
	}); err != nil {
		fmt.Fprintf(w, "wt: WARNING prune failed: %v\n", err)
	}

	fmt.Fprintf(w, "wt: removed %s\n", name)
	return nil
}

// deleteBranch deletes branch — outright if safe, otherwise with `git branch
// -d`, asking before forcing it if git refuses (e.g. not fully merged). A
// branch it can't or isn't allowed to delete is reported on w and kept.
func deleteBranch(mainDir, branch string, safe bool, w io.Writer) {
	label := "deleting branch " + branch
	err := progress.Run(w, label, func() error {
		return git.BranchDelete(mainDir, branch, safe)
	})
	if err == nil {
		return
	}

	reason := strings.TrimSuffix(err.Error(), ".")
	ok, promptErr := picker.Confirm(fmt.Sprintf("%s. Delete branch %s anyway?", reason, branch))
	if promptErr != nil { // no terminal, or the prompt was interrupted
		fmt.Fprintf(w, "wt: WARNING kept the branch: %v\n     to delete it anyway: git branch -D %s\n", err, branch)
		return
	}
	if !ok {
		fmt.Fprintf(w, "wt: kept branch %s\n", branch)
		return
	}
	if err := progress.Run(w, label, func() error {
		return git.BranchDelete(mainDir, branch, true)
	}); err != nil {
		fmt.Fprintf(w, "wt: WARNING kept the branch: %v\n", err)
	}
}

type reviewResult int

const (
	reviewClean reviewResult = iota
	reviewForce
	reviewCancel
)

// reviewUnsaved lists uncommitted changes and unpushed commits in target. If
// there are none it returns reviewClean. Otherwise it shows a menu — show
// details, open in the editor, force delete, cancel. "Show details" returns
// to the menu; "Open in editor" opens the worktree and cancels, so the user
// can clean up and rerun wt rm.
func reviewUnsaved(cfg config.Config, mainDir string, target git.Worktree, name string, w io.Writer) (reviewResult, error) {
	const (
		optDetails = iota
		optOpen
		optForce
		optCancel
	)
	labels := []string{
		"Show details",
		"Open in editor (cancels removal)",
		"Force delete (discard changes)",
		"Cancel",
	}

	var status, unpushed []string
	if err := progress.Run(w, "checking for uncommitted changes", func() (err error) {
		status, err = git.StatusLines(target.Path)
		return err
	}); err != nil {
		return reviewCancel, err
	}
	if err := progress.Run(w, "checking for unpushed commits", func() (err error) {
		unpushed, err = git.UnpushedCommits(target.Path, defaultRef(mainDir))
		return err
	}); err != nil {
		return reviewCancel, err
	}
	if len(status) == 0 && len(unpushed) == 0 {
		return reviewClean, nil
	}

	printUnsaved(w, name, status, unpushed)

	for {
		choice, err := picker.Choose("What now?", labels)
		if err != nil {
			return reviewCancel, err
		}
		switch choice {
		case optDetails:
			printDetails(w, target.Path, status, unpushed)
		case optOpen:
			if err := editor.Open(cfg.Editor, target.Path); err != nil {
				return reviewCancel, err
			}
			return reviewCancel, nil
		case optForce:
			return reviewForce, nil
		default:
			return reviewCancel, nil
		}
	}
}

// defaultRef returns origin's default branch as a ref ("origin/main"), or ""
// if it can't be resolved — the base UnpushedCommits compares against.
func defaultRef(mainDir string) string {
	def, err := git.DefaultBranch(mainDir)
	if err != nil || def == "" {
		return ""
	}
	return "origin/" + def
}

func printUnsaved(w io.Writer, name string, status, unpushed []string) {
	fmt.Fprintf(w, "\nwt: %s has work that would be lost:\n", name)
	if len(status) > 0 {
		fmt.Fprintf(w, "  %d uncommitted file(s)\n", len(status))
	}
	if len(unpushed) > 0 {
		fmt.Fprintf(w, "  %d commit(s) not on any remote or in the default branch\n", len(unpushed))
	}
	fmt.Fprintln(w)
}

func printDetails(w io.Writer, dir string, status, unpushed []string) {
	if len(status) > 0 {
		fmt.Fprintln(w, "\nUncommitted:")
		for _, l := range status {
			fmt.Fprintf(w, "  %s\n", l)
		}
		if stat, err := git.DiffStat(dir); err == nil && stat != "" {
			fmt.Fprintf(w, "\n%s\n", stat)
		}
	}
	if len(unpushed) > 0 {
		fmt.Fprintln(w, "\nNot on any remote:")
		for _, l := range unpushed {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	fmt.Fprintln(w)
}

// Open opens the worktree named name in the configured editor — or, if name
// is empty, prompts the user to pick one via an interactive picker (the main
// checkout is offered as an option, labeled "(main)"). Status messages are
// written to w.
func Open(cfg config.Config, mainDir, name string, w io.Writer) error {
	var dir string
	if name == "" {
		entries, err := git.WorktreeList(mainDir)
		if err != nil {
			return err
		}
		target, err := picker.SelectWorktree("open", entries, mainDir)
		if err != nil {
			return err
		}
		dir = target.Path
	} else {
		dir = filepath.Join(Dir(cfg, mainDir), name)
		if _, err := os.Stat(dir); err != nil {
			return fmt.Errorf("%s does not exist", dir)
		}
	}

	fmt.Fprintf(w, "wt: opening %s\n", dir)
	return editor.Open(cfg.Editor, dir)
}
