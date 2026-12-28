package event

// SessionRatePayload carries the main agent's (the conversation's own) rounded
// output rate. Every surface's main view renders exactly this number and never
// recomputes it.
type SessionRatePayload struct {
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}

// SubagentRatePayload carries one subagent's own rounded output rate, tagged
// with the roster key of the subagent it belongs to: the subagent view's
// footer renders this number, the main view's rate never includes it.
type SubagentRatePayload struct {
	AgentID               string  `json:"agent_id,omitempty"`
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}
