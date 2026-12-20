package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClientTCPHealthAuthAndAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED","message":"bad token"}}`))
			return
		}
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","schema_version":"1.0","pid":42,"uptime_sec":5,"active_runs":0,"provider_configured":true,"provider":"openai","db_ok":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	home := t.TempDir()
	desc := DaemonDescriptor{
		Version:   "1.0",
		PID:       42,
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "secret-tok",
		StartedAt: "2026-12-20T03:00:00Z",
	}
	raw, _ := json.Marshal(desc)
	if err := os.WriteFile(DescriptorPath(home), raw, 0o600); err != nil {
		t.Fatalf("write daemon.json: %v", err)
	}

	c, err := NewFromHome(home)
	if err != nil {
		t.Fatalf("NewFromHome: %v", err)
	}
	health, err := c.Health(context.Background())
	if err != nil {
		t.Fatalf("Health failed: %v", err)
	}
	if health.Status != "ok" || health.Provider != "openai" {
		t.Fatalf("unexpected health: %+v", health)
	}

	badClient, err := NewFromDescriptor(&DaemonDescriptor{
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "wrong",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor: %v", err)
	}
	_, err = badClient.Health(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if apiErr.StatusCode != 401 || apiErr.Code != "UNAUTHORIZED" {
		t.Fatalf("unexpected apiErr: %+v", apiErr)
	}
}

func TestClientUnixSocketTransport(t *testing.T) {
	// Keep socket path short to stay well under Windows AF_UNIX ~108-byte limit.
	sockPath := filepath.Join(os.TempDir(), fmt.Sprintf("bz-%d-%d.sock", os.Getpid(), rand.Intn(100000)))
	_ = os.Remove(sockPath)
	t.Cleanup(func() { _ = os.Remove(sockPath) })

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("AF_UNIX not available in this environment: %v", err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer unix-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","schema_version":"1.0","pid":99,"uptime_sec":1,"active_runs":0,"provider_configured":false,"db_ok":true}`))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	c, err := NewFromDescriptor(&DaemonDescriptor{
		Version:   "1.0",
		Transport: "unix",
		Endpoint:  sockPath,
		AuthToken: "unix-tok",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor unix: %v", err)
	}
	health, err := c.Health(context.Background())
	if err != nil {
		t.Fatalf("unix Health failed: %v", err)
	}
	if health.PID != 99 {
		t.Fatalf("expected PID 99, got %d", health.PID)
	}
}

func TestClientStreamRunEventsAndLargeFrame(t *testing.T) {
	largeChunk := strings.Repeat("A", 120*1024)
	var seenAfterSeq string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAfterSeq = r.URL.Query().Get("after_seq")
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		writeEvent := func(seq int, evType string, payload any) {
			pBytes, _ := json.Marshal(payload)
			env := SSEEnvelope{
				SchemaVersion: "1.0",
				Seq:           seq,
				Timestamp:     "2026-12-20T03:00:00Z",
				SessionID:     "ses_1",
				RunID:         "run_1",
				Type:          evType,
				Payload:       pBytes,
			}
			raw, _ := json.Marshal(env)
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, evType, string(raw))
			if flusher != nil {
				flusher.Flush()
			}
		}

		writeEvent(2, "text_delta", TextDeltaPayload{Delta: largeChunk, Role: "assistant"})
		writeEvent(3, "token_usage", TokenUsagePayload{
			Provider:       "openai",
			Model:          "gpt-4o-mini",
			Tier:           "tier_fast",
			TotalTokens:    1200,
			CallCostUSD:    0.0004,
			RunCostUSD:     0.0004,
			SessionCostUSD: 0.0004,
		})
		writeEvent(4, "run_completed", RunCompletedPayload{
			Status:    "completed",
			FinalText: largeChunk,
		})
	}))
	defer srv.Close()

	c, err := NewFromDescriptor(&DaemonDescriptor{
		Transport: "tcp",
		Endpoint:  srv.URL,
		AuthToken: "tok",
	})
	if err != nil {
		t.Fatalf("NewFromDescriptor: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := c.StreamRunEvents(ctx, "run_1", 1)
	if err != nil {
		t.Fatalf("StreamRunEvents: %v", err)
	}

	var received []SSEEnvelope
	for item := range stream {
		if item.Err != nil {
			t.Fatalf("stream error: %v", item.Err)
		}
		received = append(received, *item.Envelope)
	}
	if seenAfterSeq != "1" {
		t.Fatalf("expected after_seq=1, got %q", seenAfterSeq)
	}
	if len(received) != 3 {
		t.Fatalf("expected 3 events, got %d", len(received))
	}
	delta, err := DecodePayload[TextDeltaPayload](received[0])
	if err != nil || len(delta.Delta) != len(largeChunk) {
		t.Fatalf("expected %d-byte delta, got len=%d err=%v", len(largeChunk), len(delta.Delta), err)
	}
	usage, err := DecodePayload[TokenUsagePayload](received[1])
	if err != nil || usage.TotalTokens != 1200 {
		t.Fatalf("unexpected usage: %+v err=%v", usage, err)
	}
}
