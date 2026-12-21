package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func getFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestResolveDaemonCommandStandaloneFallsBackToUVX(t *testing.T) {
	t.Setenv("BIZAGENT_DAEMON_BIN", "")
	t.Setenv("BIZAGENT_DAEMON_PACKAGE", "")

	// 1) Standalone mode (agentDir == "") falls back to uvx --from bizagent-daemon>=0.2.0 bizagent-daemon
	cmd, isUVX, err := ResolveDaemonCommand(t.TempDir(), "", []string{"--home", "/tmp/h", "--workspace", "/tmp/w"})
	if err != nil {
		t.Fatalf("ResolveDaemonCommand standalone failed: %v", err)
	}
	if !isUVX {
		t.Fatalf("expected isUVX=true in standalone fallback, got cmd=%v", cmd.Args)
	}
	joined := strings.Join(cmd.Args, " ")
	if !strings.Contains(joined, "--from bizagent-daemon>=0.2.0 bizagent-daemon --home /tmp/h --workspace /tmp/w") {
		t.Fatalf("unexpected standalone uvx args: %v", cmd.Args)
	}

	// 2) Respects BIZAGENT_DAEMON_PACKAGE override
	t.Setenv("BIZAGENT_DAEMON_PACKAGE", "bizagent-daemon==0.2.0")
	cmdPinned, isUVX2, err := ResolveDaemonCommand(t.TempDir(), "", []string{"--home", "/tmp/h"})
	if err != nil {
		t.Fatalf("ResolveDaemonCommand pinned package failed: %v", err)
	}
	if !isUVX2 || !strings.Contains(strings.Join(cmdPinned.Args, " "), "--from bizagent-daemon==0.2.0 bizagent-daemon") {
		t.Fatalf("unexpected pinned uvx args: %v", cmdPinned.Args)
	}

	// 3) Respects explicit BIZAGENT_DAEMON_BIN override
	t.Setenv("BIZAGENT_DAEMON_BIN", "/opt/custom/bizagent-daemon")
	cmdBin, isUVX3, err := ResolveDaemonCommand(t.TempDir(), "", []string{"--home", "/tmp/h"})
	if err != nil {
		t.Fatalf("ResolveDaemonCommand custom bin failed: %v", err)
	}
	if isUVX3 || len(cmdBin.Args) < 3 || cmdBin.Args[0] != "/opt/custom/bizagent-daemon" {
		t.Fatalf("unexpected custom bin args: %v (isUVX=%v)", cmdBin.Args, isUVX3)
	}
}

func TestStandaloneEnsureRunningOutsideRepoViaUVX(t *testing.T) {
	// Capture absolute path to local agent/ before changing cwd outside the repo.
	repoAgentDir, err := FindAgentDir("")
	if err != nil {
		t.Fatalf("FindAgentDir in repo: %v", err)
	}

	// Change working directory to an isolated temp dir with NO agent/ folder in any parent dir.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	isolatedWD := t.TempDir()
	if err := os.Chdir(isolatedWD); err != nil {
		t.Fatalf("Chdir to isolated temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if _, findErr := FindAgentDir(""); findErr == nil {
		t.Fatalf("expected FindAgentDir to fail outside repo in %s", isolatedWD)
	}

	// Point uvx --from at the local repo agent/ path so the test exercises real uvx offline.
	t.Setenv("BIZAGENT_AGENT_DIR", "")
	t.Setenv("BIZAGENT_DAEMON_BIN", "")
	t.Setenv("BIZAGENT_DAEMON_PACKAGE", repoAgentDir)

	homeDir := filepath.Join(t.TempDir(), "home")
	port := getFreePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	launched, err := EnsureRunning(ctx, EnsureOptions{
		HomeDir:      homeDir,
		AutoStart:    true,
		Port:         port,
		StartTimeout: 60 * time.Second,
		KeepDetached: true,
		ExtraEnv: []string{
			"BIZAGENT_MOCK_LLM=1",
			"PYDANTIC_AI_NO_BANNER=1",
			"PYDANTIC_AI_NO_VERSION_CHECK=1",
		},
	})
	if err != nil {
		logBytes, _ := os.ReadFile(filepath.Join(homeDir, "daemon.log"))
		t.Fatalf("EnsureRunning via standalone uvx failed: %v\ndaemon.log:\n%s", err, string(logBytes))
	}
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer sCancel()
		_ = StopAndWait(sCtx, homeDir, true, 6*time.Second)
	})

	health, err := launched.Client.Health(ctx)
	if err != nil {
		t.Fatalf("Health check after standalone uvx launch failed: %v", err)
	}
	if health.Status != "ok" || !health.DBOK {
		t.Fatalf("unexpected health response: %+v", health)
	}
}
