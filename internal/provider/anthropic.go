package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Anthropic adapts the Messages API. System messages become the top-level
// "system" field because Anthropic does not accept role "system" in messages.
type Anthropic struct {
	name, baseURL, apiKey, model string
	client                       *http.Client
}

func NewAnthropic(name, baseURL, apiKey, model string) *Anthropic {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	return &Anthropic{name: name, baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, model: model,
		client: &http.Client{Timeout: 120 * time.Second}}
}

func (a *Anthropic) Name() string { return a.name }

func (a *Anthropic) Complete(ctx context.Context, req Request) (*Response, error) {
	var system []string
	var msgs []Message
	for _, m := range req.Messages {
		if m.Role == "system" {
			system = append(system, m.Content)
			continue
		}
		msgs = append(msgs, m)
	}
	max := req.MaxTokens
	if max <= 0 {
		max = 1024 // Anthropic requires max_tokens
	}
	in := map[string]any{"model": a.model, "messages": msgs, "max_tokens": max}
	if len(system) > 0 {
		in["system"] = strings.Join(system, "\n")
	}
	var out struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	hdr := map[string]string{"x-api-key": a.apiKey, "anthropic-version": "2023-06-01"}
	if err := doJSON(ctx, a.client, a.name, a.baseURL+"/v1/messages", hdr, in, &out); err != nil {
		return nil, err
	}
	var sb strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	if sb.Len() == 0 {
		return nil, &Error{Provider: a.name, Status: 200, Kind: KindTransient, Err: fmt.Errorf("malformed response: no text content")}
	}
	return &Response{Content: sb.String(), Model: out.Model,
		InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens}, nil
}
