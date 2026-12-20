package minimax

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// ModelInfo is one entry of the plan's model list: the request model id, the
// display name when the server sends one, and the model's context window from
// a snapshot that states one (0 when the listing states none, leaving the
// catalog to answer).
type ModelInfo struct {
	ID            string
	Name          string
	ContextWindow int64
}

// FallbackModelIDs is what a sign-in offers when the live list cannot be read:
// the models the official agent client's first-run catalog ships, its default
// (MiniMax-M3.1 Flash) first. Their windows, input kinds and thinking levels
// come from the shipped catalog, so nothing about them is restated here.
var FallbackModelIDs = []string{"MiniMax-M3.1-Flash", "MiniMax-M3", "MiniMax-M4"}

// FetchModels lists the models this sign-in may call.
//
// MiniMax Code reads the official model catalog snapshot the desktop client
// syncs (GET <origin>/mavis/api/v1/models?region=&buildEnv=): its models and
// model_order are what that client offers. The CLI grant reads the
// Anthropic-compatible listing (GET <base>/v1/models) — data[].id is what both
// MiniMax surfaces send, and models[]/strings are accepted for an upstream
// that renames the member — and the ids are returned in listing order.
func (c *Client) FetchModels(ctx context.Context) ([]ModelInfo, error) {
	var endpoint string
	parse := parseModelList
	switch c.Identity {
	case IdentityCode:
		endpoint = modelConfigURL(c.Identity, c.Region)
		if endpoint == "" {
			return nil, fmt.Errorf("MiniMax has no model catalog host for %s/%s", c.Identity, c.Region)
		}
		parse = parseModelSnapshot
	default:
		base := InferenceBase(c.Identity, c.Region)
		if base == "" {
			return nil, fmt.Errorf("MiniMax has no inference base for %s/%s", c.Identity, c.Region)
		}
		endpoint = base + "/v1/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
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
	models, err := parse(body)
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

// parseModelSnapshot reads the official model catalog snapshot the MiniMax
// Code client syncs: providers[providerId=minimax].config carries a models map
// and the model_order list that decides the client's display order. Models the
// order does not name follow in sorted order, so the listing is deterministic.
func parseModelSnapshot(body []byte) ([]ModelInfo, error) {
	var envelope struct {
		Providers []struct {
			ProviderID string `json:"providerId"`
			Config     struct {
				Models map[string]struct {
					Name  string `json:"name"`
					Limit struct {
						Context int64 `json:"context"`
					} `json:"limit"`
					ContextWindowOptions []int64 `json:"context_window_options"`
				} `json:"models"`
				ModelOrder []string `json:"model_order"`
			} `json:"config"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	for _, provider := range envelope.Providers {
		if !strings.EqualFold(strings.TrimSpace(provider.ProviderID), "minimax") {
			continue
		}
		type snapshotModel struct {
			name   string
			window int64
		}
		entries := make(map[string]snapshotModel, len(provider.Config.Models))
		for id, model := range provider.Config.Models {
			if trimmed := strings.TrimSpace(id); trimmed != "" {
				entries[trimmed] = snapshotModel{
					name:   strings.TrimSpace(model.Name),
					window: maxContextWindow(model.Limit.Context, model.ContextWindowOptions),
				}
			}
		}
		seen := make(map[string]bool, len(entries))
		models := make([]ModelInfo, 0, len(entries))
		add := func(id string) {
			id = strings.TrimSpace(id)
			entry, ok := entries[id]
			if !ok || seen[id] {
				return
			}
			seen[id] = true
			models = append(models, ModelInfo{ID: id, Name: entry.name, ContextWindow: entry.window})
		}
		for _, id := range provider.Config.ModelOrder {
			add(id)
		}
		rest := make([]string, 0, len(entries)-len(models))
		for id := range entries {
			if !seen[id] {
				rest = append(rest, id)
			}
		}
		sort.Strings(rest)
		for _, id := range rest {
			add(id)
		}
		return models, nil
	}
	return nil, fmt.Errorf("response has no minimax provider")
}

// maxContextWindow takes the largest window a snapshot states for one model:
// limit.context and every context_window_options entry. A context window
// stated as a range is read at its maximum (owner 2026-12-20); 0 when the
// snapshot states none.
func maxContextWindow(limit int64, options []int64) int64 {
	largest := limit
	if largest < 0 {
		largest = 0
	}
	for _, option := range options {
		if option > largest {
			largest = option
		}
	}
	return largest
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
