package agentws

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func TestAgentsConfigModelsHandlersTableDriven(t *testing.T) {
	var mu sync.RWMutex
	ag := appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "row-1"},
	}}
	rows := []turn.ModelRecord{{
		ModelID: "row-1", Provider: "openai", APIModel: "gpt-x", ContextWindow: 128000, CanReason: true,
	}}
	h := &Handler{Home: t.TempDir()}
	h.Config = func() *appcfg.Root {
		mu.RLock()
		defer mu.RUnlock()
		defs := make(map[string]appcfg.AgentDefinition, len(ag.Definitions))
		for k, v := range ag.Definitions {
			defs[k] = v
		}
		return &appcfg.Root{Agents: appcfg.AgentsSection{Definitions: defs}}
	}
	h.Deps.UpdateAgentsSection = func(ctx context.Context, fn func(*appcfg.AgentsSection) error) error {
		mu.Lock()
		defer mu.Unlock()
		next := appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{}}
		for k, v := range ag.Definitions {
			next.Definitions[k] = v
		}
		if err := fn(&next); err != nil {
			return err
		}
		ag = next
		return nil
	}
	h.Deps.ListModels = func(ctx context.Context) ([]turn.ModelRecord, error) { return rows, nil }

	// agents.list initial contains main.
	l0, rerr := h.agentConfigDispatch("agents.list", rawJSON(map[string]any{}))
	if rerr != nil || len(l0.(map[string]any)["agents"].([]map[string]any)) != 1 {
		t.Fatalf("initial agents.list wrong: %v %v", l0, rerr)
	}

	// create ok then duplicate already exists message.
	cr, rerr := h.agentConfigDispatch("agents.create", rawJSON(map[string]any{"agentId": "sa-user-1", "name": "User One"}))
	if rerr != nil || cr.(map[string]any)["ok"] != true {
		t.Fatalf("create failed: %v %v", cr, rerr)
	}
	_, rerr = h.agentConfigDispatch("agents.create", rawJSON(map[string]any{"agentId": "sa-user-1"}))
	if rerr == nil || rerr.Code != CodeInvalidRequest || !strings.Contains(rerr.Message, "already exists") || rerr.Details["reason"] != ReasonAlreadyExists {
		t.Fatalf("duplicate create wrong error: %+v", rerr)
	}
	if !ag.Definitions["sa-user-1"].Primary {
		t.Fatal("created definition missing Primary=true (not a primary agent)")
	}

	// Invalid agent IDs rejected.
	for _, bad := range []string{"", "bad:id", "a/b", "a b"} {
		if _, rerr := h.agentConfigDispatch("agents.create", rawJSON(map[string]any{"agentId": bad})); rerr == nil {
			t.Fatalf("invalid agentId %q accepted", bad)
		}
	}

	// agents.list contains new id.
	l1, _ := h.agentConfigDispatch("agents.list", rawJSON(map[string]any{}))
	foundInList := false
	for _, item := range l1.(map[string]any)["agents"].([]map[string]any) {
		if item["id"] == "sa-user-1" {
			foundInList = true
		}
	}
	if !foundInList {
		t.Fatalf("created agent missing from agents.list: %v", l1)
	}

	// config.get shape parsed.agents.entries.
	cg, rerr := h.agentConfigDispatch("config.get", rawJSON(map[string]any{}))
	if rerr != nil {
		t.Fatal(rerr)
	}
	entries := cg.(map[string]any)["parsed"].(map[string]any)["agents"].(map[string]any)["entries"].(map[string]any)
	if _, ok := entries["sa-user-1"]; !ok {
		t.Fatalf("config.get entries missing sa-user-1: %v", entries)
	}
	if _, ok := entries["main"]; !ok {
		t.Fatal("config.get entries missing main")
	}

	// models.list & workspace.models.list shape checks via JSON round trip.
	ml, rerr := h.agentConfigDispatch("models.list", rawJSON(map[string]any{}))
	if rerr != nil {
		t.Fatal(rerr)
	}
	mb, _ := json.Marshal(ml)
	var mlJSON struct {
		Models         []map[string]any `json:"models"`
		DecisionModels []map[string]any `json:"decisionModels"`
	}
	if err := json.Unmarshal(mb, &mlJSON); err != nil || mlJSON.DecisionModels == nil || len(mlJSON.DecisionModels) != 0 {
		t.Fatalf("decisionModels must be [] not null: %s", mb)
	}
	if mlJSON.Models[0]["id"] != "row-1" || mlJSON.Models[0]["provider"] != "openai" {
		t.Fatalf("models.list id/provider wrong: %v", mlJSON.Models)
	}

	wm, rerr := h.agentConfigDispatch("workspace.models.list", rawJSON(map[string]any{}))
	if rerr != nil {
		t.Fatal(rerr)
	}
	wmRow := wm.(map[string]any)["models"].([]map[string]any)[0]
	for _, k := range []string{"id", "provider", "name", "contextWindow", "reasoning", "input", "api"} {
		if _, ok := wmRow[k]; !ok {
			t.Fatalf("workspace.models.list missing field %q: %v", k, wmRow)
		}
	}
	if wmRow["id"] != "row-1" || wmRow["contextWindow"].(int64) != 128000 || wmRow["reasoning"] != true {
		t.Fatalf("workspace.models.list row values wrong: %v", wmRow)
	}
}
