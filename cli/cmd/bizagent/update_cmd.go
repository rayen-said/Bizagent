package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/updater"
)

type updateCLIOptions struct {
	HomeDir    string
	CheckOnly  bool
	Tag        string
	Repo       string
	JSONOutput bool
	APIBaseURL string
	Out        io.Writer
}

func runSelfUpdateCLI(ctx context.Context, opts updateCLIOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	homeDir, err := config.HomeDir(opts.HomeDir)
	if err != nil {
		return err
	}
	u := updater.New(homeDir)
	if strings.TrimSpace(opts.Repo) != "" {
		u.Repo = strings.TrimSpace(opts.Repo)
	}
	if strings.TrimSpace(opts.APIBaseURL) != "" {
		u.APIBaseURL = strings.TrimSpace(opts.APIBaseURL)
	}
	if envAPI := strings.TrimSpace(os.Getenv("BIZAGENT_UPDATE_API_URL")); envAPI != "" && opts.APIBaseURL == "" {
		u.APIBaseURL = envAPI
	}

	if opts.CheckOnly {
		info, err := u.CheckLatest(ctx, opts.Tag)
		if err != nil {
			return err
		}
		if opts.JSONOutput {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(info)
		}
		if info.UpdateAvailable {
			fmt.Fprintf(out, "Update available: v%s -> v%s\nRelease: %s\nRun `bizagent update` or `bizagent --update` to install.\n",
				info.CurrentVersion, info.LatestVersion, info.ReleaseURL)
		} else {
			fmt.Fprintf(out, "bizagent is up to date (v%s; latest: v%s).\n", info.CurrentVersion, info.LatestVersion)
		}
		return nil
	}

	res, err := u.SelfUpdate(ctx, opts.Tag)
	if err != nil {
		return err
	}

	// If updated and an idle local daemon is running, stop it cleanly and refresh uvx daemon cache.
	if res.Updated {
		st := daemon.Status(ctx, homeDir)
		if st.Running && st.Health != nil && st.Health.ActiveRuns == 0 {
			_ = daemon.StopAndWait(ctx, homeDir, false, 3*time.Second)
		}
		refreshUVXDaemonCache(ctx)
	}

	if opts.JSONOutput {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Fprintln(out, res.Message)
	if res.Updated {
		if res.ChecksumVerified {
			fmt.Fprintln(out, "SHA-256 checksum verified.")
		}
		if res.DaemonWrapperFixed {
			fmt.Fprintln(out, "Updated local daemon launcher version requirement.")
		}
	}
	return nil
}

func newUpdateCmd(rootOpts *RootOptions) *cobra.Command {
	var (
		checkOnly  bool
		tag        string
		repo       string
		jsonOutput bool
	)

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check for and install the latest bizagent release from GitHub Releases",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSelfUpdateCLI(cmd.Context(), updateCLIOptions{
				HomeDir:    rootOpts.HomeDir,
				CheckOnly:  checkOnly,
				Tag:        tag,
				Repo:       repo,
				JSONOutput: jsonOutput,
				Out:        cmd.OutOrStdout(),
			})
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check whether a newer release is available without downloading")
	cmd.Flags().StringVar(&tag, "version", "", "Install a specific release tag (e.g. v0.3.0)")
	cmd.Flags().StringVar(&repo, "repo", "", "Override GitHub repository (default rayen-said/Bizagent)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output update check/result as JSON")
	return cmd
}

func refreshUVXDaemonCache(ctx context.Context) {
	uvxPath, err := exec.LookPath("uvx")
	if err != nil {
		if home, hErr := os.UserHomeDir(); hErr == nil {
			bin := "uvx"
			if runtime.GOOS == "windows" {
				bin = "uvx.exe"
			}
			candidate := filepath.Join(home, ".local", "bin", bin)
			if _, sErr := os.Stat(candidate); sErr == nil {
				uvxPath = candidate
				err = nil
			}
		}
	}
	if err != nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(rCtx, uvxPath, "--upgrade-package", "bizagent-daemon", "--from", daemon.DefaultDaemonPackageSpec(), "bizagent-daemon", "--help")
	_ = cmd.Run()
}
