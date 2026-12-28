package event

// SessionRatePayload carries the session's rounded output rate. Every surface
// renders exactly this number and never recomputes it.
type SessionRatePayload struct {
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}
