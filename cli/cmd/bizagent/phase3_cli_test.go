package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/hermes/bizagent/cli/internal/client"
	"github.com/hermes/bizagent/cli/internal/config"
)

func TestDaemonStatusAndStopCommands(t *testing.T) {
	home := t.TempDir()

	// 1) Stopped status --json
	root := NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--home", home, "daemon", "status", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("daemon status failed: %v", err)
	}
	var st map[string]any
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("parse status json: %v\n%s", err, out.String())
	}
	if st["running"] != false {
		t.Fatalf("expected running=false, got %+v", st)
	}

	// 2) Running mock daemon -> status reports running, non-forced stop reports DAEMON_BUSY
	var forceReceived bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/health":
			_, _ = w.Write([]byte(`{"status":"ok","schema_version":"1.0","pid":777,"uptime_sec":12,"active_runs":1,"provider_configured":true,"provider":"ollama","models":{"tier_fast":"llama3.2","tier_reasoning":"qwen2.5"},"spend":{"daily_spend_usd":0,"daily_cap_usd":5,"monthly_spend_usd":0,"monthly_cap_usd":50},"db_ok":true}`))
		case "/v1/daemon/shutdown":
			var req client.ShutdownRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if !req.Force {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"DAEMON_BUSY","message":"active runs"}}`))
				return
			}
			forceReceived = true
			_ = os.Remove(client.DescriptorPath(home))
			_, _ = w.Write([]byte(`{"status":"shutting_down"}`))
		}
	}))
	defer srv.Close()

	descBytes, _ := json.Marshal(client.DaemonDescriptor{
		Version:   "1.0",
		PID:       777,
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "tok",
	})
	_ = os.WriteFile(client.DescriptorPath(home), descBytes, 0o600)

	// Non-forced stop should surface actionable DAEMON_BUSY error
	rootBusy := NewRootCmd()
	rootBusy.SetArgs([]string{"--home", home, "daemon", "stop"})
	err := rootBusy.Execute()
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected actionable --force error on DAEMON_BUSY, got: %v", err)
	}

	// Forced stop succeeds
	rootForce := NewRootCmd()
	var stopOut bytes.Buffer
	rootForce.SetOut(&stopOut)
	rootForce.SetArgs([]string{"--home", home, "daemon", "stop", "--force", "--timeout", "1s"})
	if err := rootForce.Execute(); err != nil {
		// Note: httptest server stays up on /v1/health even after daemon.json is removed;
		// ensure force shutdown request was actually delivered.
		if !forceReceived {
			t.Fatalf("forced shutdown not delivered: %v", err)
		}
	}
	if !forceReceived {
		t.Fatal("expected force=true shutdown request")
	}
}

func TestRunHeadlessCronReadsStdinAndOutputsJSON(t *testing.T) {
	home := t.TempDir()
	if err := config.Save(home, config.Config{Provider: "ollama"}); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	var capturedHeadless bool
	var capturedPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","schema_version":"1.0","pid":10,"uptime_sec":1,"active_runs":0,"provider_configured":true,"db_ok":true}`))
		case "/v1/config/credentials":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"configured":true,"provider":"ollama","tier_fast_model":"llama3.2","tier_reasoning_model":"qwen2.5"}`))
		case "/v1/sessions":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"ses_cron","title":"Headless Cron Run","created_at":"2026-12-20T04:00:00Z","updated_at":"2026-12-20T04:00:00Z","total_cost_usd":0}`))
		case "/v1/sessions/ses_cron/runs":
			var req client.CreateRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			capturedHeadless = req.Headless
			capturedPrompt = req.Prompt
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"run_id":"run_cron","session_id":"ses_cron","status":"running","events_url":"/v1/runs/run_cron/events"}`))
		case "/v1/runs/run_cron/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "id: 1\nevent: run_started\ndata: {\"schema_version\":\"1.0\",\"seq\":1,\"timestamp\":\"2026-12-20T04:00:00Z\",\"session_id\":\"ses_cron\",\"run_id\":\"run_cron\",\"type\":\"run_started\",\"payload\":{\"provider\":\"ollama\",\"model\":\"llama3.2\",\"tier\":\"tier_fast\"}}\n\n")
			fmt.Fprint(w, "id: 2\nevent: text_delta\ndata: {\"schema_version\":\"1.0\",\"seq\":2,\"timestamp\":\"2026-12-20T04:00:01Z\",\"session_id\":\"ses_cron\",\"run_id\":\"run_cron\",\"type\":\"text_delta\",\"payload\":{\"delta\":\"Nightly report OK\",\"role\":\"assistant\"}}\n\n")
			fmt.Fprint(w, "id: 3\nevent: token_usage\ndata: {\"schema_version\":\"1.0\",\"seq\":3,\"timestamp\":\"2026-12-20T04:00:01Z\",\"session_id\":\"ses_cron\",\"run_id\":\"run_cron\",\"type\":\"token_usage\",\"payload\":{\"provider\":\"ollama\",\"model\":\"llama3.2\",\"tier\":\"tier_fast\",\"input_tokens\":40,\"output_tokens\":10,\"total_tokens\":50,\"call_cost_usd\":0,\"run_cost_usd\":0,\"session_cost_usd\":0,\"daily_spend_usd\":0,\"daily_cap_usd\":5,\"monthly_spend_usd\":0,\"monthly_cap_usd\":50,\"context_used_tokens\":50,\"context_window_tokens\":32768,\"context_utilization_pct\":0.15}}\n\n")
			fmt.Fprint(w, "id: 4\nevent: run_completed\ndata: {\"schema_version\":\"1.0\",\"seq\":4,\"timestamp\":\"2026-12-20T04:00:01Z\",\"session_id\":\"ses_cron\",\"run_id\":\"run_cron\",\"type\":\"run_completed\",\"payload\":{\"status\":\"completed\",\"final_text\":\"Nightly report OK\",\"usage_summary\":{\"input_tokens\":40,\"output_tokens\":10,\"total_tokens\":50,\"run_cost_usd\":0}}}\n\n")
		}
	}))
	defer srv.Close()

	descBytes, _ := json.Marshal(client.DaemonDescriptor{
		Version:   "1.0",
		PID:       10,
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "tok",
	})
	_ = os.WriteFile(client.DescriptorPath(home), descBytes, 0o600)

	root := NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetIn(strings.NewReader("Run nightly cashflow summary"))
	root.SetArgs([]string{"--home", home, "run", "--headless", "--json", "--timeout", "10s"})
	if err := root.Execute(); err != nil {
		t.Fatalf("bizagent run --headless --json failed: %v", err)
	}

	if !capturedHeadless || capturedPrompt != "Run nightly cashflow summary" {
		t.Fatalf("unexpected headless request: headless=%v prompt=%q", capturedHeadless, capturedPrompt)
	}
	var parsed runJSONResult
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("parse json output: %v\n%s", err, out.String())
	}
	if parsed.Output != "Nightly report OK" || parsed.Tier != "tier_fast" || parsed.Tokens != 50 {
		t.Fatalf("unexpected JSON output: %+v", parsed)
	}
}
