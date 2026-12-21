package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	maxSSELineBytes    = 4 * 1024 * 1024 // 4 MiB for large tool diffs / Markdown frames
)

// Client communicates with the local Python PydanticAI daemon over Unix socket or 127.0.0.1 TCP.
type Client struct {
	baseURL      string
	authToken    string
	httpClient   *http.Client
	streamClient *http.Client
	descriptor   DaemonDescriptor
}

// DescriptorPath returns <homeDir>/daemon.json.
func DescriptorPath(homeDir string) string {
	return filepath.Join(homeDir, "daemon.json")
}

// LoadDescriptor reads and parses <homeDir>/daemon.json.
func LoadDescriptor(homeDir string) (*DaemonDescriptor, error) {
	raw, err := os.ReadFile(DescriptorPath(homeDir))
	if err != nil {
		return nil, err
	}
	var desc DaemonDescriptor
	if err := json.Unmarshal(raw, &desc); err != nil {
		return nil, fmt.Errorf("parse daemon.json: %w", err)
	}
	if desc.Endpoint == "" || desc.AuthToken == "" {
		return nil, fmt.Errorf("invalid daemon.json: missing endpoint or auth_token")
	}
	return &desc, nil
}

// NewFromHome loads <homeDir>/daemon.json and constructs a connected Client.
func NewFromHome(homeDir string) (*Client, error) {
	desc, err := LoadDescriptor(homeDir)
	if err != nil {
		return nil, err
	}
	return NewFromDescriptor(desc)
}

// NewFromDescriptor constructs a Client configured for either Unix socket or loopback TCP transport.
func NewFromDescriptor(desc *DaemonDescriptor) (*Client, error) {
	if desc == nil {
		return nil, fmt.Errorf("daemon descriptor is nil")
	}
	var tr *http.Transport
	var baseURL string

	switch desc.Transport {
	case "unix":
		sockPath := desc.Endpoint
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		tr = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", sockPath)
			},
		}
		baseURL = "http://unix"
	case "tcp", "":
		tr = &http.Transport{
			DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		}
		baseURL = strings.TrimRight(desc.Endpoint, "/")
	default:
		return nil, fmt.Errorf("unsupported daemon transport %q", desc.Transport)
	}

	return &Client{
		baseURL:      baseURL,
		authToken:    desc.AuthToken,
		httpClient:   &http.Client{Transport: tr, Timeout: defaultHTTPTimeout},
		streamClient: &http.Client{Transport: tr, Timeout: 0},
		descriptor:   *desc,
	}, nil
}

func (c *Client) Descriptor() DaemonDescriptor {
	return c.descriptor
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, respOut any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.authToken)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeAPIError(resp.StatusCode, rawResp)
	}

	if respOut != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

func decodeAPIError(statusCode int, body []byte) error {
	var env ErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && (env.Error.Code != "" || env.Error.Message != "") {
		return &APIError{
			StatusCode: statusCode,
			Code:       env.Error.Code,
			Message:    env.Error.Message,
			Details:    env.Error.Details,
		}
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(statusCode)
	}
	return &APIError{StatusCode: statusCode, Message: msg}
}

func (c *Client) Health(ctx context.Context) (*HealthResponse, error) {
	var out HealthResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Shutdown(ctx context.Context, force bool) (*ShutdownResponse, error) {
	var out ShutdownResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/daemon/shutdown", ShutdownRequest{Force: force}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) TestProvider(ctx context.Context, req ProviderTestRequest) (*ProviderTestResponse, error) {
	if req.ProviderID == "" && req.Provider != "" {
		req.ProviderID = req.Provider
	}
	if req.Provider == "" && req.ProviderID != "" {
		req.Provider = req.ProviderID
	}
	var out ProviderTestResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/providers/test", req, &out); err != nil {
		return nil, err
	}
	if out.Provider == "" && out.ProviderID != "" {
		out.Provider = out.ProviderID
	}
	return &out, nil
}

func (c *Client) ConfigureCredentials(ctx context.Context, req CredentialsConfigRequest) (*CredentialsConfigResponse, error) {
	if req.ProviderID == "" && req.Provider != "" {
		req.ProviderID = req.Provider
	}
	if req.Provider == "" && req.ProviderID != "" {
		req.Provider = req.ProviderID
	}
	var out CredentialsConfigResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/config/credentials", req, &out); err != nil {
		return nil, err
	}
	if out.Provider == "" && out.ProviderID != "" {
		out.Provider = out.ProviderID
	}
	return &out, nil
}

func (c *Client) CreateSession(ctx context.Context, title string) (*SessionSummary, error) {
	var out SessionSummary
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions", CreateSessionRequest{Title: title}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListSessions(ctx context.Context) ([]SessionSummary, error) {
	var out SessionListResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions", nil, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (c *Client) GetSession(ctx context.Context, sessionID string) (*SessionDetail, error) {
	var out SessionDetail
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions/"+sessionID, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) StartRun(ctx context.Context, sessionID string, req CreateRunRequest) (*CreateRunResponse, error) {
	var out CreateRunResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/"+sessionID+"/runs", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) CancelRun(ctx context.Context, runID string) (*CancelRunResponse, error) {
	var out CancelRunResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/runs/"+runID+"/cancel", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SubmitApproval(ctx context.Context, approvalID string, req ApprovalDecisionRequest) (*ApprovalDecisionResponse, error) {
	var out ApprovalDecisionResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/approvals/"+approvalID, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// StreamRunEvents opens GET /v1/runs/{run_id}/events?after_seq=... and streams parsed SSE frames.
func (c *Client) StreamRunEvents(ctx context.Context, runID string, afterSeq int) (<-chan StreamItem, error) {
	if afterSeq < 0 {
		afterSeq = 0
	}
	url := fmt.Sprintf("%s/v1/runs/%s/events?after_seq=%d", c.baseURL, runID, afterSeq)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build SSE request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.authToken)
	req.Header.Set("Accept", "text/event-stream")
	if afterSeq > 0 {
		req.Header.Set("Last-Event-ID", strconv.Itoa(afterSeq))
	}

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, decodeAPIError(resp.StatusCode, raw)
	}

	ch := make(chan StreamItem, 32)
	go func() {
		defer resp.Body.Close()
		defer close(ch)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), maxSSELineBytes)

		var eventType string
		var dataLines []string

		flush := func() bool {
			if len(dataLines) == 0 {
				eventType = ""
				return true
			}
			rawJSON := strings.Join(dataLines, "\n")
			dataLines = dataLines[:0]
			evName := eventType
			eventType = ""

			var env SSEEnvelope
			if err := json.Unmarshal([]byte(rawJSON), &env); err != nil {
				select {
				case ch <- StreamItem{Err: fmt.Errorf("decode SSE frame: %w", err)}:
				case <-ctx.Done():
				}
				return false
			}
			if env.Type == "" && evName != "" {
				env.Type = evName
			}
			select {
			case ch <- StreamItem{Envelope: &env}:
			case <-ctx.Done():
				return false
			}
			return !env.IsTerminal()
		}

		for scanner.Scan() {
			line := strings.TrimRight(scanner.Text(), "\r")
			if line == "" {
				if !flush() {
					return
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue // SSE comment
			}
			if strings.HasPrefix(line, "event:") {
				eventType = strings.TrimSpace(line[len("event:"):])
			} else if strings.HasPrefix(line, "data:") {
				data := line[len("data:"):]
				if strings.HasPrefix(data, " ") {
					data = data[1:]
				}
				dataLines = append(dataLines, data)
			}
		}

		if len(dataLines) > 0 {
			flush()
		}

		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			select {
			case ch <- StreamItem{Err: err}:
			case <-ctx.Done():
			}
		}
	}()

	return ch, nil
}
