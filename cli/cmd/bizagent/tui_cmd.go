package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
	"github.com/hermes/bizagent/cli/internal/daemon"
	"github.com/hermes/bizagent/cli/internal/tui"
)

func newTUICmd(rootOpts *RootOptions) *cobra.Command {
	var (
		sessionID string
		resume    bool
	)

	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Launch the interactive Bubble Tea terminal interface",
		RunE: func(cmd *cobra.Command, args []string) error {
			homeDir, err := config.HomeDir(rootOpts.HomeDir)
			if err != nil {
				return err
			}
			cfg, err := config.Load(homeDir)
			if err != nil {
				return fmt.Errorf("load configuration (run `bizagent init` first): %w", err)
			}

			launched, err := daemon.EnsureRunning(cmd.Context(), daemon.EnsureOptions{
				HomeDir:      homeDir,
				AutoStart:    true,
				StartTimeout: 12 * time.Second,
				KeepDetached: true,
			})
			if err != nil {
				return err
			}
			c := launched.Client

			secrets := config.NewOSKeyringStore()
			if err := daemon.SyncCredentials(cmd.Context(), c, cfg, secrets); err != nil {
				return err
			}

			sid := strings.TrimSpace(sessionID)
			if sid == "" && resume {
				sessions, listErr := c.ListSessions(cmd.Context())
				if listErr == nil && len(sessions) > 0 {
					sid = sessions[0].SessionID
				}
			}

			var initialMessages []client.MessageRecord
			var attachRunID string
			if sid == "" {
				ses, err := c.CreateSession(cmd.Context(), "Interactive Session")
				if err != nil {
					return err
				}
				sid = ses.SessionID
			} else {
				if detail, dErr := c.GetSession(cmd.Context(), sid); dErr == nil {
					initialMessages = detail.Messages
					if detail.ActiveRunID != nil {
						attachRunID = *detail.ActiveRunID
					}
				}
			}

			var initDaily, initMonthly float64
			if health, err := c.Health(cmd.Context()); err == nil {
				initDaily = health.Spend.DailySpendUSD
				initMonthly = health.Spend.MonthlySpendUSD
			}

			darkBg := true
			if isatty.IsTerminal(os.Stdout.Fd()) {
				darkBg = lipgloss.HasDarkBackground()
			}

			noIcons := rootOpts.NoIcons || cfg.NoIcons
			autoUpdate := cfg.AutoUpdateEnabled()
			enableUpdateCheck := autoUpdate && !isTruthyEnv("BIZAGENT_NO_UPDATE_CHECK")

			model := tui.NewModel(tui.ModelOptions{
				Client:              c,
				HomeDir:             homeDir,
				Secrets:             secrets,
				SessionID:           sid,
				Provider:            cfg.Provider,
				FastModel:           cfg.TierFastModel,
				ReasoningModel:      cfg.TierReasoningModel,
				DefaultTier:         cfg.DefaultTier,
				DailyCapUSD:         cfg.DailyCapUSD,
				MonthlyCapUSD:       cfg.MonthlyCapUSD,
				InitialDailySpend:   initDaily,
				InitialMonthlySpend: initMonthly,
				InitialMessages:     initialMessages,
				AttachRunID:         attachRunID,
				NoIcons:             noIcons,
				DarkBackground:      darkBg,
				AutoUpdate:          autoUpdate,
				EnableUpdateCheck:   enableUpdateCheck,
			})

			p := tea.NewProgram(model, tea.WithAltScreen())
			_, err = p.Run()
			return err
		},
	}

	cmd.Flags().StringVar(&sessionID, "session", "", "Resume an existing session ID (re-attaches to active background runs)")
	cmd.Flags().BoolVar(&resume, "resume", false, "Resume the most recent session")
	return cmd
}
