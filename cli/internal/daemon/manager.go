package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
)

// EnsureOptions controls daemon discovery and optional auto-launch.
type EnsureOptions struct {
	HomeDir      string
	AgentDir     string
	WorkspaceDir string
	AutoStart    bool
	Port         int
	StartTimeout time.Duration
	ExtraEnv     []string
	KeepDetached bool
}

// LaunchResult returns the connected Client plus any child process handle if started by this call.
type LaunchResult struct {
	Client  *client.Client
	Started bool
	Cmd     *exec.Cmd
}

// DaemonStatus summarizes local daemon reachability and stale-descriptor state.
type DaemonStatus struct {
	Running         bool                     `json:"running"`
	StaleDescriptor bool                     `json:"stale_descriptor"`
	Descriptor      *client.DaemonDescriptor `json:"descriptor,omitempty"`
	Health          *client.HealthResponse   `json:"health,omitempty"`
}

// Status probes <homeDir>/daemon.json and GET /v1/health.
func Status(ctx context.Context, homeDir string) DaemonStatus {
	desc, err := client.LoadDescriptor(homeDir)
	if err != nil {
		return DaemonStatus{Running: false}
	}
	c, err := client.NewFromDescriptor(desc)
	if err != nil {
		return DaemonStatus{Running: false, StaleDescriptor: true, Descriptor: desc}
	}
	hCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	health, err := c.Health(hCtx)
	if err != nil {
		return DaemonStatus{Running: false, StaleDescriptor: true, Descriptor: desc}
	}
	return DaemonStatus{
		Running:    true,
		Descriptor: desc,
		Health:     health,
	}
}

// StopAndWait requests graceful (or forced) shutdown and waits for daemon.json removal and endpoint exit.
func StopAndWait(ctx context.Context, homeDir string, force bool, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	st := Status(ctx, homeDir)
	if !st.Running {
		if st.StaleDescriptor {
			_ = os.Remove(client.DescriptorPath(homeDir))
		}
		return nil
	}
	c, err := client.NewFromDescriptor(st.Descriptor)
	if err != nil {
		return err
	}
	if _, err := c.Shutdown(ctx, force); err != nil {
		return err
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_, statErr := os.Stat(client.DescriptorPath(homeDir))
		hCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		_, hErr := c.Health(hCtx)
		cancel()
		if os.IsNotExist(statErr) && hErr != nil {
			// Brief settle on Windows so daemon.log/state.db file handles finish closing.
			time.Sleep(100 * time.Millisecond)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("daemon shutdown requested, but endpoint remained reachable after %s", timeout)
}

// FindAgentDir locates the Python agent/ directory containing pyproject.toml.
func FindAgentDir(explicit string) (string, error) {
	candidates := []string{}
	if strings.TrimSpace(explicit) != "" {
		candidates = append(candidates, explicit)
	}
	if envDir := strings.TrimSpace(os.Getenv("BIZAGENT_AGENT_DIR")); envDir != "" {
		candidates = append(candidates, envDir)
	}
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for i := 0; i < 6; i++ {
			candidates = append(candidates, filepath.Join(dir, "agent"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "agent"),
			filepath.Join(exeDir, "..", "agent"),
			filepath.Join(exeDir, "..", "..", "agent"),
		)
	}

	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(abs, "pyproject.toml")); err == nil {
			return abs, nil
		}
	}
	return "", fmt.Errorf("could not locate Python agent/ directory (set BIZAGENT_AGENT_DIR)")
}

// EnsureRunning connects to a healthy local daemon or optionally spawns one.
func EnsureRunning(ctx context.Context, opts EnsureOptions) (*LaunchResult, error) {
	if c, err := client.NewFromHome(opts.HomeDir); err == nil {
		hCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, hErr := c.Health(hCtx)
		cancel()
		if hErr == nil {
			return &LaunchResult{Client: c, Started: false}, nil
		}
	}

	if !opts.AutoStart {
		return nil, fmt.Errorf("local bizagent daemon is not running (run `bizagent daemon start`)")
	}

	// Clean up stale daemon.json left behind by a crashed previous daemon before spawning.
	_ = os.Remove(client.DescriptorPath(opts.HomeDir))

	var agentDir string
	if strings.TrimSpace(opts.AgentDir) != "" || strings.TrimSpace(os.Getenv("BIZAGENT_AGENT_DIR")) != "" {
		found, err := FindAgentDir(opts.AgentDir)
		if err != nil {
			return nil, err
		}
		agentDir = found
	} else {
		if found, err := FindAgentDir(""); err == nil {
			agentDir = found
		}
	}

	args := []string{"--home", opts.HomeDir}
	wsDir := strings.TrimSpace(opts.WorkspaceDir)
	if wsDir == "" {
		if cwd, cwdErr := os.Getwd(); cwdErr == nil {
			wsDir = cwd
		}
	}
	if wsDir != "" {
		args = append(args, "--workspace", wsDir)
	}
	if opts.Port > 0 {
		args = append(args, "--transport", "tcp", "--host", "127.0.0.1", "--port", fmt.Sprintf("%d", opts.Port))
	}

	cmd, isUVX, err := ResolveDaemonCommand(opts.HomeDir, agentDir, args)
	if err != nil {
		return nil, err
	}
	if agentDir != "" {
		cmd.Dir = agentDir
	} else if wsDir != "" {
		cmd.Dir = wsDir
	}
	cmd.Env = append(os.Environ(), opts.ExtraEnv...)
	configureDetached(cmd)

	// Redirect daemon logs to <homeDir>/daemon.log so TUI stdout/stderr stays clean.
	if err := os.MkdirAll(opts.HomeDir, 0o700); err != nil {
		return nil, fmt.Errorf("create daemon home dir: %w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(opts.HomeDir, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, fmt.Errorf("start local Python daemon: %w", err)
	}
	if logFile != nil {
		_ = logFile.Close()
	}

	timeout := opts.StartTimeout
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	if isUVX && timeout < 90*time.Second {
		timeout = 90 * time.Second
	}
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c, err := client.NewFromHome(opts.HomeDir); err == nil {
			hCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
			_, hErr := c.Health(hCtx)
			cancel()
			if hErr == nil {
				if opts.KeepDetached && cmd.Process != nil {
					_ = cmd.Process.Release()
				}
				return &LaunchResult{Client: c, Started: true, Cmd: cmd}, nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	return nil, fmt.Errorf("timed out waiting for local daemon to become healthy (see %s)", filepath.Join(opts.HomeDir, "daemon.log"))
}

// DefaultDaemonPackageSpec returns the PyPI requirement passed to `uvx --from` for standalone installs.
func DefaultDaemonPackageSpec() string {
	if pkg := strings.TrimSpace(os.Getenv("BIZAGENT_DAEMON_PACKAGE")); pkg != "" {
		return pkg
	}
	return "bizagent-daemon>=0.2.0"
}

// ResolveDaemonCommand selects the best daemon executable:
// 1) Explicit BIZAGENT_DAEMON_BIN override
// 2) Local monorepo agent/.venv or `uv run --directory <agentDir>` when agentDir is present
// 3) Standalone fallback: sibling native binary -> `uvx --from bizagent-daemon>=0.2.0 bizagent-daemon` -> `uv tool run` -> `bizagent-daemon` on PATH
func ResolveDaemonCommand(homeDir, agentDir string, daemonArgs []string) (*exec.Cmd, bool, error) {
	if bin := strings.TrimSpace(os.Getenv("BIZAGENT_DAEMON_BIN")); bin != "" {
		return exec.Command(bin, daemonArgs...), false, nil
	}

	if strings.TrimSpace(agentDir) != "" {
		var venvBin string
		if runtime.GOOS == "windows" {
			venvBin = filepath.Join(agentDir, ".venv", "Scripts", "bizagent-daemon.exe")
		} else {
			venvBin = filepath.Join(agentDir, ".venv", "bin", "bizagent-daemon")
		}
		if _, err := os.Stat(venvBin); err == nil {
			return exec.Command(venvBin, daemonArgs...), false, nil
		}

		if uvPath, err := lookPathWithUserLocal("uv"); err == nil {
			args := append([]string{"run", "--directory", agentDir, "bizagent-daemon"}, daemonArgs...)
			return exec.Command(uvPath, args...), false, nil
		}
		return nil, false, errors.New("could not find agent/.venv bizagent-daemon binary or uv on PATH")
	}

	// Standalone binary mode (no local agent/ folder):
	// Check for a sibling native frozen daemon binary (Windows .exe; POSIX only if explicitly preferred).
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		if runtime.GOOS == "windows" {
			sibling := filepath.Join(exeDir, "bizagent-daemon.exe")
			if info, sErr := os.Stat(sibling); sErr == nil && !info.IsDir() {
				return exec.Command(sibling, daemonArgs...), false, nil
			}
		} else if strings.TrimSpace(os.Getenv("BIZAGENT_PREFER_SIBLING_DAEMON")) == "1" {
			sibling := filepath.Join(exeDir, "bizagent-daemon")
			if info, sErr := os.Stat(sibling); sErr == nil && !info.IsDir() {
				return exec.Command(sibling, daemonArgs...), false, nil
			}
		}
	}

	pkg := DefaultDaemonPackageSpec()
	if uvxPath, err := lookPathWithUserLocal("uvx"); err == nil {
		args := append([]string{"--from", pkg, "bizagent-daemon"}, daemonArgs...)
		return exec.Command(uvxPath, args...), true, nil
	}
	if uvPath, err := lookPathWithUserLocal("uv"); err == nil {
		args := append([]string{"tool", "run", "--from", pkg, "bizagent-daemon"}, daemonArgs...)
		return exec.Command(uvPath, args...), true, nil
	}

	// Last-resort fallback: `bizagent-daemon` on PATH or under <homeDir>/bin
	if daemonPath, err := exec.LookPath("bizagent-daemon"); err == nil {
		return exec.Command(daemonPath, daemonArgs...), false, nil
	}
	if strings.TrimSpace(homeDir) != "" {
		candidates := []string{filepath.Join(homeDir, "bin", "bizagent-daemon")}
		if runtime.GOOS == "windows" {
			candidates = []string{
				filepath.Join(homeDir, "bin", "bizagent-daemon.exe"),
				filepath.Join(homeDir, "bin", "bizagent-daemon.cmd"),
			}
		}
		for _, c := range candidates {
			if info, sErr := os.Stat(c); sErr == nil && !info.IsDir() {
				return exec.Command(c, daemonArgs...), false, nil
			}
		}
	}

	return nil, false, errors.New("could not start local bizagent daemon: install 'uv' (https://docs.astral.sh/uv/) so bizagent can launch 'bizagent-daemon' via uvx, or set BIZAGENT_DAEMON_BIN")
}

func lookPathWithUserLocal(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	binName := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(binName), ".exe") {
		binName += ".exe"
	}
	candidates := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", binName),
			filepath.Join(home, ".cargo", "bin", binName),
		)
		if runtime.GOOS == "windows" {
			candidates = append(candidates, filepath.Join(home, "scoop", "shims", binName))
		}
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates,
			filepath.Join("/opt/homebrew/bin", binName),
			filepath.Join("/usr/local/bin", binName),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("%s not found on PATH", name)
}

// SyncCredentials retrieves the BYOK key from OS keyring and loads it into daemon memory.
func SyncCredentials(ctx context.Context, c *client.Client, cfg *config.Config, secrets config.SecretStore) error {
	if err := cfg.Normalize(); err != nil {
		return err
	}
	var apiKeyPtr *string
	if config.IsLocalEndpoint(cfg.Provider, cfg.BaseURL) {
		if key, err := secrets.GetAPIKey(cfg.Provider); err == nil && strings.TrimSpace(key) != "" {
			apiKeyPtr = &key
		}
	} else {
		key, err := secrets.GetAPIKey(cfg.Provider)
		if err != nil {
			return fmt.Errorf("load %s API key from OS keyring (run `bizagent init`): %w", cfg.Provider, err)
		}
		apiKeyPtr = &key
	}
	var baseURLPtr *string
	if strings.TrimSpace(cfg.BaseURL) != "" {
		u := cfg.BaseURL
		baseURLPtr = &u
	}
	fast := cfg.TierFastModel
	reasoning := cfg.TierReasoningModel
	_, err := c.ConfigureCredentials(ctx, client.CredentialsConfigRequest{
		ProviderID:         cfg.Provider,
		Provider:           cfg.Provider,
		Adapter:            cfg.Adapter,
		APIKey:             apiKeyPtr,
		BaseURL:            baseURLPtr,
		TierFastModel:      &fast,
		TierReasoningModel: &reasoning,
		DailyCapUSD:        cfg.DailyCapUSD,
		MonthlyCapUSD:      cfg.MonthlyCapUSD,
	})
	return err
}
