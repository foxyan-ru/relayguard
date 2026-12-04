package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// OpenAI talks to any OpenAI-compatible /chat/completions endpoint
// (OpenAI, vLLM, Ollama, LM Studio, other gateways...).
type OpenAI struct {
	name, baseURL, apiKey, model string
	client                       *http.Client
}

func NewOpenAI(name, baseURL, apiKey, model string) *OpenAI {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &OpenAI{name: name, baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, model: model,
		client: &http.Client{Timeout: 120 * time.Second}}
}

func (o *OpenAI) Name() string { return o.name }

func (o *OpenAI) Complete(ctx context.Context, req Request) (*Response, error) {
	in := map[string]any{"model": o.model, "messages": req.Messages}
	if req.MaxTokens > 0 {
		in["max_tokens"] = req.MaxTokens
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	hdr := map[string]string{"Authorization": "Bearer " + o.apiKey}
	if err := doJSON(ctx, o.client, o.name, o.baseURL+"/chat/completions", hdr, in, &out); err != nil {
		return nil, err
	}
	if len(out.Choices) == 0 {
		return nil, &Error{Provider: o.name, Status: 200, Kind: KindTransient, Err: fmt.Errorf("malformed response: no choices")}
	}
	return &Response{Content: out.Choices[0].Message.Content, Model: out.Model,
		InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}, nil
}
