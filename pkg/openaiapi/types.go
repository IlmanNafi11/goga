package openaiapi

// Wire types for the OpenAI-compatible surface (contracts.md O1).
// All fields are additive-friendly: consumers ignore unknown fields, so we
// never use DisallowUnknownFields and never reuse a field name with new meaning.

// Message is a chat message; also used as the streaming delta.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Usage is token accounting reported by the provider.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Choice is one completion choice. FinishReason stays null (not omitted)
// in chunks, matching the contract example.
type Choice struct {
	Index        int      `json:"index"`
	Message      *Message `json:"message,omitempty"`
	Delta        *Message `json:"delta,omitempty"`
	FinishReason *string  `json:"finish_reason"`
}

// Completion is the non-streaming response object (chat.completion).
type Completion struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

// Chunk is one SSE data event (chat.completion.chunk).
type Chunk struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
}

// ChatRequest is the parsed subset of the OpenAI request the proxy needs.
// Every other OpenAI field is forwarded verbatim by the proxy from the raw body.
type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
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
