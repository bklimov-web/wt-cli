// Command wt creates git worktrees with local files and deps in place.
package main

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/urfave/cli/v3"

	"github.com/bklimov-web/wt-cli/internal/config"
	"github.com/bklimov-web/wt-cli/internal/git"
	"github.com/bklimov-web/wt-cli/internal/worktree"
)

// version is set at release time by goreleaser (-X main.version=...). For
// other builds it stays "dev" and resolveVersion falls back to module info.
var version = "dev"

// resolveVersion returns the release version, or — for `go install
// ...@vX.Y.Z` builds, which don't get the ldflag — the module version
// recorded in the binary.
func resolveVersion() string {
	if version != "dev" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return version
}

func main() {
	cmd := &cli.Command{
		Name:    "wt",
		Usage:   "create git worktrees with local files and deps in place",
		Version: resolveVersion(),
		Commands: []*cli.Command{
			initCommand(),
			newCommand(),
			lsCommand(),
			rmCommand(),
			openCommand(),
			pathCommand(),
		},
	}

	if err := cmd.Run(context.Background(), os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "wt: %v\n", err)
		os.Exit(1)
	}
}

// setup resolves the main checkout and loads its config — the first step of
// every command below.
func setup() (mainDir string, cfg config.Config, err error) {
	mainDir, err = git.MainDir()
	if err != nil {
		return "", config.Config{}, err
	}
	cfg, err = config.Load(mainDir)
	if err != nil {
		return "", config.Config{}, err
	}
	return mainDir, cfg, nil
}

func initCommand() *cli.Command {
	return &cli.Command{
		Name:  "init",
		Usage: "scaffold a .wt.toml by detecting an install step and env files",
		Action: func(_ context.Context, _ *cli.Command) error {
			mainDir, err := git.MainDir()
			if err != nil {
				return err
			}
			return worktree.Init(mainDir, os.Stdout)
		},
	}
}

func newCommand() *cli.Command {
	return &cli.Command{
		Name:      "new",
		Usage:     "create a worktree from origin's default branch",
		ArgsUsage: "<name> [branch]",
		Action: func(_ context.Context, cmd *cli.Command) error {
			name := cmd.Args().Get(0)
			branch := cmd.Args().Get(1)
			if name == "" {
				return fmt.Errorf("name required")
			}

			mainDir, cfg, err := setup()
			if err != nil {
				return err
			}

			dir, err := worktree.New(cfg, mainDir, name, branch, os.Stdout)
			if err != nil && dir != "" {
				return fmt.Errorf("%w (partial worktree left at %s)", err, dir)
			}
			return err
		},
	}
}

func lsCommand() *cli.Command {
	return &cli.Command{
		Name:  "ls",
		Usage: "list worktrees (branch first, then path)",
		Action: func(_ context.Context, _ *cli.Command) error {
			mainDir, err := git.MainDir()
			if err != nil {
				return err
			}
			return worktree.List(mainDir, os.Stdout)
		},
	}
}

func rmCommand() *cli.Command {
	return &cli.Command{
		Name:      "rm",
		Usage:     "remove a worktree and delete its branch (interactive picker if name omitted)",
		ArgsUsage: "[name]",
		Flags: []cli.Flag{
			&cli.BoolFlag{
				Name:    "force",
				Aliases: []string{"f"},
				Usage:   "skip the uncommitted/unpushed check and discard any changes (an unmerged branch is deleted only after asking)",
			},
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			name := cmd.Args().Get(0)

			mainDir, cfg, err := setup()
			if err != nil {
				return err
			}

			return worktree.Remove(cfg, mainDir, name, cmd.Bool("force"), os.Stdout)
		},
	}
}

func openCommand() *cli.Command {
	return &cli.Command{
		Name:      "open",
		Usage:     "open a worktree in the configured editor (interactive picker if name omitted)",
		ArgsUsage: "[name]",
		Action: func(_ context.Context, cmd *cli.Command) error {
			name := cmd.Args().Get(0)

			mainDir, cfg, err := setup()
			if err != nil {
				return err
			}

			return worktree.Open(cfg, mainDir, name, os.Stdout)
		},
	}
}

func pathCommand() *cli.Command {
	return &cli.Command{
		Name:      "path",
		Usage:     "print the worktree path (interactive picker if name omitted)",
		ArgsUsage: "[name]",
		Action: func(_ context.Context, cmd *cli.Command) error {
			name := cmd.Args().Get(0)

			mainDir, cfg, err := setup()
			if err != nil {
				return err
			}

			dir, err := worktree.Path(cfg, mainDir, name)
			if err != nil {
				return err
			}

			fmt.Fprintln(os.Stdout, dir)
			return nil
		},
	}
}
