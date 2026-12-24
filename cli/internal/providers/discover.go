package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const defaultDiscoveryTimeout = 10 * time.Second

// AuthError indicates that live model discovery failed authentication (HTTP 401 or 403).
type AuthError struct {
	ProviderID string
	StatusCode int
	Body       string
}

func (e *AuthError) Error() string {
	return fmt.Sprintf("authentication failed (%d) for provider %q: check your API key", e.StatusCode, e.ProviderID)
}

// IsAuthError reports whether err represents an HTTP 401/403 API key failure.
func IsAuthError(err error) bool {
	var target *AuthError
	return errors.As(err, &target)
}

// UnsupportedDiscoveryError indicates the provider does not expose a compatible /models endpoint (e.g. 404).
type UnsupportedDiscoveryError struct {
	ProviderID string
	StatusCode int
	Reason     string
}

func (e *UnsupportedDiscoveryError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("live model discovery unsupported (%d) for provider %q", e.StatusCode, e.ProviderID)
	}
	return fmt.Sprintf("live model discovery unsupported for provider %q: %s", e.ProviderID, e.Reason)
}

// IsDiscoveryUnsupported reports whether err indicates /models is unsupported and callers should fall back.
func IsDiscoveryUnsupported(err error) bool {
	var target *UnsupportedDiscoveryError
	return errors.As(err, &target)
}

// DiscoverModels queries the provider's live /models endpoint using the supplied API key
// and returns alphabetically sorted model IDs.
func DiscoverModels(ctx context.Context, provider ProviderMeta, apiKey string) ([]string, error) {
	return DiscoverModelsWithClient(ctx, &http.Client{Timeout: defaultDiscoveryTimeout}, provider, apiKey)
}

// DiscoverModelsWithClient queries the provider's live /models endpoint using a custom http.Client.
func DiscoverModelsWithClient(
	ctx context.Context,
	httpClient *http.Client,
	provider ProviderMeta,
	apiKey string,
) ([]string, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultDiscoveryTimeout}
	}

	reqCtx, cancel := context.WithTimeout(ctx, defaultDiscoveryTimeout)
	defer cancel()

	id := strings.ToLower(strings.TrimSpace(provider.ID))
	adapter := strings.ToLower(strings.TrimSpace(provider.Adapter))
	key := strings.TrimSpace(apiKey)

	var (
		req *http.Request
		err error
	)

	switch {
	case adapter == "anthropic" || id == "anthropic":
		base := strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
		if base == "" {
			base = "https://api.anthropic.com"
		}
		endpoint := base + "/v1/models"
		if strings.HasSuffix(base, "/v1") {
			endpoint = base + "/models"
		}
		req, err = http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		req.Header.Set("anthropic-version", "2023-06-01")

	case adapter == "google" || id == "google" || id == "gemini":
		base := strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
		if base == "" {
			base = "https://generativelanguage.googleapis.com/v1beta"
		}
		endpoint := base + "/models"
		if !strings.Contains(base, "/v1beta") && !strings.Contains(base, "/v1") {
			endpoint = base + "/v1beta/models"
		}
		return discoverGoogleModels(reqCtx, httpClient, id, endpoint, key)

	default:
		base := strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
		if base == "" {
			base = knownBaseURLs[id]
		}
		if base == "" {
			return nil, &UnsupportedDiscoveryError{ProviderID: id, Reason: "base_url is empty"}
		}
		endpoint := base + "/models"
		req, err = http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &AuthError{
			ProviderID: id,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(bodyBytes)),
		}
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		return nil, &UnsupportedDiscoveryError{
			ProviderID: id,
			StatusCode: resp.StatusCode,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("provider %q /models returned HTTP %d", id, resp.StatusCode)
	}

	models, err := parseDiscoveredModels(bodyBytes)
	if err != nil {
		return nil, &UnsupportedDiscoveryError{ProviderID: id, Reason: err.Error()}
	}
	if len(models) == 0 {
		return nil, &UnsupportedDiscoveryError{ProviderID: id, Reason: "no models returned"}
	}
	return models, nil
}

func discoverGoogleModels(
	ctx context.Context,
	httpClient *http.Client,
	providerID, baseEndpoint, apiKey string,
) ([]string, error) {
	seen := make(map[string]bool)
	out := make([]string, 0)
	pageToken := ""

	for page := 0; page < 5; page++ {
		parsedURL, err := url.Parse(baseEndpoint)
		if err != nil {
			return nil, err
		}
		q := parsedURL.Query()
		q.Set("pageSize", "1000")
		if apiKey != "" {
			q.Set("key", apiKey)
		}
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		parsedURL.RawQuery = q.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, &AuthError{
				ProviderID: providerID,
				StatusCode: resp.StatusCode,
				Body:       strings.TrimSpace(string(bodyBytes)),
			}
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
			return nil, &UnsupportedDiscoveryError{
				ProviderID: providerID,
				StatusCode: resp.StatusCode,
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("provider %q /models returned HTTP %d", providerID, resp.StatusCode)
		}

		var payload struct {
			Models []struct {
				ID                         string   `json:"id"`
				Name                       string   `json:"name"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(bodyBytes, &payload); err != nil {
			return nil, &UnsupportedDiscoveryError{ProviderID: providerID, Reason: err.Error()}
		}

		for _, item := range payload.Models {
			if len(item.SupportedGenerationMethods) > 0 && !supportsMethod(item.SupportedGenerationMethods, "generateContent") {
				continue
			}
			rawID := item.ID
			if rawID == "" {
				rawID = item.Name
			}
			clean := strings.TrimPrefix(strings.TrimSpace(rawID), "models/")
			if clean == "" || isNonChatGoogleModel(clean) || seen[clean] {
				continue
			}
			seen[clean] = true
			out = append(out, clean)
		}
		for _, item := range payload.Data {
			clean := strings.TrimPrefix(strings.TrimSpace(item.ID), "models/")
			if clean == "" || isNonChatGoogleModel(clean) || seen[clean] {
				continue
			}
			seen[clean] = true
			out = append(out, clean)
		}

		pageToken = strings.TrimSpace(payload.NextPageToken)
		if pageToken == "" {
			break
		}
	}

	if len(out) == 0 {
		return nil, &UnsupportedDiscoveryError{ProviderID: providerID, Reason: "no chat-capable models returned"}
	}
	sort.Strings(out)
	return out, nil
}

func supportsMethod(methods []string, want string) bool {
	for _, m := range methods {
		if strings.EqualFold(strings.TrimSpace(m), want) {
			return true
		}
	}
	return false
}

func isNonChatGoogleModel(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	return lower == "aqa" ||
		strings.Contains(lower, "embedding") ||
		strings.HasPrefix(lower, "imagen-") ||
		strings.HasPrefix(lower, "veo-") ||
		strings.HasSuffix(lower, "-tts") ||
		strings.Contains(lower, "-tts-")
}

func parseDiscoveredModels(raw []byte) ([]string, error) {
	var envelope struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	out := make([]string, 0)
	add := func(rawID string) {
		clean := strings.TrimSpace(rawID)
		clean = strings.TrimPrefix(clean, "models/")
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}

	for _, item := range envelope.Data {
		add(item.ID)
	}
	for _, item := range envelope.Models {
		if item.ID != "" {
			add(item.ID)
		} else {
			add(item.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}
