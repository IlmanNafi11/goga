package openaiapi

// Wire types for the OpenAI-compatible surface (contracts.md O1).
// All fields are additive-friendly: consumers ignore unknown fields, so we
// never use DisallowUnknownFields and never reuse a field name with new meaning.

// Usage is token accounting reported by the provider.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Model is one entry of the OpenAI-compatible GET /v1/models list (O25).
type Model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// ModelList is the GET /v1/models response (O25).
type ModelList struct {
	Object string  `json:"object"`
	Data   []Model `json:"data"`
}
