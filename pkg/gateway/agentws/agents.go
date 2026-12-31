package agentws

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

var errAgentAlreadyExists = errors.New("agent already exists")

func IsAgentConfigMethod(method string) bool {
	switch method {
	case "agents.list", "agents.create", "config.get", "models.list", "workspace.models.list":
		return true
	default:
		return false
	}
}

func (h *Handler) handleAgentConfig(c *Conn, f Frame) {
	payload, rpcErr := h.agentConfigDispatch(f.Method, f.Params)
	if rpcErr != nil {
		_ = c.SendError(f.ID, rpcErr)
		return
	}
	_ = c.SendResponse(f.ID, payload)
}

func validAgentID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(":/\\", r) {
			return false
		}
	}
	return true
}

func (h *Handler) composedRoot() *appcfg.Root {
	if h.Config != nil {
		return h.Config()
	}
	if h.Deps.Env != nil && h.Deps.Env.Deps != nil {
		return h.Deps.Env.Deps.Config()
	}
	return &appcfg.Root{}
}

func (h *Handler) agentConfigDispatch(method string, raw json.RawMessage) (any, *ErrorBody) {
	switch method {
	case "agents.list":
		// Entrance config sync before agent resolution (B3).
		_ = h.syncConfig(context.Background())
		cfg := h.composedRoot()
		rows := make([]map[string]any, 0, len(cfg.Agents.Definitions)+1)
		resolver, err := appcfg.NewResolver(h.homeDir(), cfg)
		if err == nil {
			for _, item := range resolver.All() {
				rows = append(rows, map[string]any{"id": item.ID})
			}
		} else {
			for id, def := range cfg.Agents.Definitions {
				if appcfg.IsEffectivePrimaryAgent(id, def) {
					rows = append(rows, map[string]any{"id": id})
				}
			}
		}
		return map[string]any{"agents": rows}, nil

	case "agents.create":
		var p struct {
			Name    string `json:"name"`
			AgentID string `json:"agentId"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, Errf(CodeInvalidRequest, "invalid agents.create params", nil)
		}
		agentID := strings.TrimSpace(p.AgentID)
		if !validAgentID(agentID) {
			return nil, Errf(CodeInvalidRequest, "invalid agentId (must be non-empty without ':' or path separators)", nil)
		}
		_ = h.syncConfig(context.Background())
		// Fast pre-check before transaction (also checked inside transaction).
		cfg := h.composedRoot()
		if _, ok := cfg.Agents.Definitions[agentID]; ok || agentID == "main" {
			return nil, Errf(CodeInvalidRequest, "agent \""+agentID+"\" already exists", map[string]any{"reason": ReasonAlreadyExists})
		}
		if h.Deps.UpdateAgentsSection == nil {
			return nil, Errf(CodeUnavailable, "agents config store unavailable", nil)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := h.Deps.UpdateAgentsSection(ctx, func(ag *appcfg.AgentsSection) error {
			if ag.Definitions == nil {
				ag.Definitions = make(map[string]appcfg.AgentDefinition)
			}
			if _, ok := ag.Definitions[agentID]; ok || agentID == "main" {
				return errAgentAlreadyExists
			}
			def := appcfg.AgentDefinition{
				Primary:     true,
				DisplayName: strings.TrimSpace(p.Name),
			}
			if def.DisplayName == "" {
				def.DisplayName = agentID
			}
			ag.Definitions[agentID] = def
			return nil
		})
		if errors.Is(err, errAgentAlreadyExists) {
			return nil, Errf(CodeInvalidRequest, "agent \""+agentID+"\" already exists", map[string]any{"reason": ReasonAlreadyExists})
		}
		if err != nil {
			return nil, Errf(CodeUnavailable, "agents.create failed: "+err.Error(), nil)
		}
		// Materialize workspace dirs on NAS and refresh sibling lists/base runners.
		_ = h.tenantWorkspace(agentID)
		if h.Deps.AgentsChanged != nil {
			h.Deps.AgentsChanged(ctx, agentID)
		}
		return map[string]any{"ok": true, "agentId": agentID}, nil

	case "config.get":
		// Entrance sync before projecting so another replica's create is visible (B3).
		_ = h.syncConfig(context.Background())
		cfg := h.composedRoot()
		entries := make(map[string]any, len(cfg.Agents.Definitions))
		resolver, _ := appcfg.NewResolver(h.homeDir(), cfg)
		wsByID := map[string]string{}
		if resolver != nil {
			for _, item := range resolver.All() {
				wsByID[item.ID] = item.WorkspaceRoot
			}
		}
		for id, def := range cfg.Agents.Definitions {
			if !appcfg.IsEffectivePrimaryAgent(id, def) {
				continue
			}
			entries[id] = map[string]any{
				"id":           id,
				"name":         def.DisplayName,
				"primary":      true,
				"defaultModel": def.DefaultModel,
				"workspace":    wsByID[id],
			}
		}
		if _, ok := entries["main"]; !ok {
			entries["main"] = map[string]any{"id": "main", "primary": true}
		}
		return map[string]any{
			"parsed": map[string]any{
				"agents": map[string]any{"entries": entries},
			},
		}, nil

	case "models.list":
		rows, perr := h.modelRecords(context.Background())
		if perr != nil {
			return nil, perr
		}
		models := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			models = append(models, map[string]any{"id": r.ModelID, "provider": r.Provider})
		}
		// decisionModels: forebrain's model catalog holds conversation chat
		// models only; there are no plugin inference-only decision models to
		// separate, so return an explicit empty array (Java filters by it).
		decision := make([]any, 0)
		return map[string]any{"models": models, "decisionModels": decision}, nil

	case "workspace.models.list":
		rows, perr := h.modelRecords(context.Background())
		if perr != nil {
			return nil, perr
		}
		models := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			input := []string{"text"}
			name := r.APIModel
			if name == "" {
				name = r.ModelID
			}
			models = append(models, map[string]any{
				"id":            r.ModelID,
				"provider":      r.Provider,
				"name":          name,
				"alias":         nil,
				"contextWindow": r.ContextWindow,
				"reasoning":     r.CanReason,
				"input":         input,
				"api":           r.APIModel,
			})
		}
		return map[string]any{"models": models}, nil

	default:
		return nil, Errf(CodeInvalidRequest, "unsupported method: "+method, nil)
	}
}

func (h *Handler) modelRecords(ctx context.Context) ([]turn.ModelRecord, *ErrorBody) {
	if h.Deps.ListModels != nil {
		rows, err := h.Deps.ListModels(ctx)
		if err != nil {
			return nil, Errf(CodeUnavailable, "model catalog query failed: "+err.Error(), nil)
		}
		if rows == nil {
			rows = []turn.ModelRecord{}
		}
		return rows, nil
	}
	// Fallback: read model rows from composed config.
	cfg := h.composedRoot()
	rows := make([]turn.ModelRecord, 0, len(cfg.LLMModels))
	for _, m := range cfg.LLMModels {
		rows = append(rows, turn.ModelRecord{ModelID: m.ID, Provider: m.Provider, APIModel: m.Model})
	}
	return rows, nil
}
