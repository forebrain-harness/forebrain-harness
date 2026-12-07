package minimax

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ModelInfo is one entry of the plan's model list: the request model id and
// the display name when the server sends one.
type ModelInfo struct {
	ID   string
	Name string
}

// FallbackModelIDs is what a sign-in offers when the live list cannot be read:
// the two models the official agent client ships, in its order (MiniMax-M3.1
// Flash is the first-run default there). Their windows, input kinds and
// thinking levels come from the shipped catalog, so nothing about them is
// restated here.
var FallbackModelIDs = []string{"MiniMax-M3.1-Flash", "MiniMax-M3"}

// FetchModels lists the models this sign-in may call.
//
// The endpoint is the plan's own list under the Anthropic-compatible root
// (GET <base>/v1/models). Its answer is read tolerantly — data[].id is what
// both MiniMax surfaces send, and models[]/strings are accepted for an upstream
// that renames the member — and the ids are returned in listing order.
func (c *Client) FetchModels(ctx context.Context) ([]ModelInfo, error) {
	base := InferenceBase(c.Identity, c.Region)
	if base == "" {
		return nil, fmt.Errorf("MiniMax has no inference base for %s/%s", c.Identity, c.Region)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return nil, fmt.Errorf("fetch MiniMax models: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch MiniMax models: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch MiniMax models: read response: %w", err)
	}
	if len(body) > maxAuthBytes {
		return nil, fmt.Errorf("fetch MiniMax models: response exceeds %d bytes", maxAuthBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &ModelsError{StatusCode: resp.StatusCode, Message: authErrorMessage(body)}
	}
	models, err := parseModelList(body)
	if err != nil {
		return nil, fmt.Errorf("fetch MiniMax models: %w", err)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("fetch MiniMax models: the listing named no models")
	}
	return models, nil
}

// ModelsError reports a non-OK model list. StatusCode carries the HTTP status
// so a caller can tell "log in again" (401) from "no plan" (403), rate limiting
// (429) and gateway faults (5xx).
type ModelsError struct {
	StatusCode int
	Message    string
}

func (e *ModelsError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("fetch MiniMax models: http %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("fetch MiniMax models: http %d", e.StatusCode)
}

// parseModelList reads the two shapes a model listing can arrive in: the
// Anthropic-compatible {"data":[{"id":…,"display_name":…}]} and a bare
// {"models":["…"]}. A body with neither member is a protocol break, not an
// empty plan.
func parseModelList(body []byte) ([]ModelInfo, error) {
	var envelope struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			Name        string `json:"name"`
		} `json:"data"`
		Models []json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if envelope.Data == nil && envelope.Models == nil {
		return nil, fmt.Errorf("response has no data or models field")
	}
	seen := make(map[string]bool)
	models := make([]ModelInfo, 0, len(envelope.Data)+len(envelope.Models))
	add := func(id, name string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		models = append(models, ModelInfo{ID: id, Name: strings.TrimSpace(name)})
	}
	for _, entry := range envelope.Data {
		add(entry.ID, firstNonEmpty(entry.DisplayName, entry.Name))
	}
	for _, raw := range envelope.Models {
		var id string
		if err := json.Unmarshal(raw, &id); err == nil {
			add(id, "")
			continue
		}
		var entry struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &entry); err == nil {
			add(entry.ID, entry.Name)
		}
	}
	return models, nil
}
