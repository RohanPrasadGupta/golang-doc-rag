package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/pipeline"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/usage"
)

var localHTTPClient = &http.Client{Timeout: 2 * time.Minute}

func EmbedTextsWith(ctx context.Context, settings pipeline.Settings, texts []string, inputType string) ([][]float64, error) {
	embeddings, _, err := EmbedTextsWithUsage(ctx, settings, texts, inputType)
	return embeddings, err
}

func EmbedTextsWithUsage(ctx context.Context, settings pipeline.Settings, texts []string, inputType string) ([][]float64, usage.Counts, error) {
	if len(texts) == 0 {
		return nil, usage.Counts{}, nil
	}
	normalized, err := settings.Normalized()
	if err != nil {
		return nil, usage.Counts{}, err
	}

	joined := strings.Join(texts, "\n")
	var embeddings [][]float64
	tokens := 0

	switch {
	case normalized.EmbeddingMode == pipeline.ModeLocal:
		embeddings, tokens, err = embedLocal(ctx, normalized, texts)
	case normalized.EmbeddingProvider == pipeline.ProviderOpenAI:
		embeddings, tokens, err = embedOpenAI(ctx, normalized, texts)
	default:
		embeddings, tokens, err = EmbedTextsKeyed(ctx, texts, inputType, normalized.EmbeddingAPIKey, normalized.EmbeddingModel)
	}
	if err != nil {
		return nil, usage.Counts{}, err
	}
	counts := usage.Counts{Sent: tokens}
	if counts.Sent <= 0 {
		counts.Sent = usage.Estimate(joined)
	}
	return embeddings, counts, nil
}

func embedLocal(ctx context.Context, settings pipeline.Settings, texts []string) ([][]float64, int, error) {
	payload := map[string]any{
		"model": settings.EmbeddingModel,
		"input": texts,
	}
	body, err := postJSON(ctx, settings.EmbeddingBaseURL+"/api/embed", settings.EmbeddingAPIKey, payload)
	if err != nil {
		return embedLocalLegacy(ctx, settings, texts)
	}
	var parsed struct {
		Embeddings      [][]float64 `json:"embeddings"`
		PromptEvalCount int         `json:"prompt_eval_count"`
		Usage           struct {
			TotalTokens  int `json:"total_tokens"`
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Embeddings) != len(texts) {
		return embedLocalLegacy(ctx, settings, texts)
	}
	tokens := parsed.PromptEvalCount
	if tokens == 0 {
		tokens = parsed.Usage.TotalTokens
	}
	if tokens == 0 {
		tokens = parsed.Usage.PromptTokens
	}
	return parsed.Embeddings, tokens, nil
}

func embedLocalLegacy(ctx context.Context, settings pipeline.Settings, texts []string) ([][]float64, int, error) {
	out := make([][]float64, len(texts))
	tokens := 0
	for i, text := range texts {
		payload := map[string]any{
			"model":  settings.EmbeddingModel,
			"prompt": text,
		}
		body, err := postJSON(ctx, settings.EmbeddingBaseURL+"/api/embeddings", settings.EmbeddingAPIKey, payload)
		if err != nil {
			return nil, 0, err
		}
		var parsed struct {
			Embedding       []float64 `json:"embedding"`
			PromptEvalCount int       `json:"prompt_eval_count"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Embedding) == 0 {
			return nil, 0, fmt.Errorf("could not read the local embedding response")
		}
		out[i] = parsed.Embedding
		tokens += parsed.PromptEvalCount
	}
	return out, tokens, nil
}

func embedOpenAI(ctx context.Context, settings pipeline.Settings, texts []string) ([][]float64, int, error) {
	payload := map[string]any{
		"model": settings.EmbeddingModel,
		"input": texts,
	}
	endpoint := settings.EmbeddingBaseURL
	if !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	body, err := postJSON(ctx, endpoint+"/embeddings", settings.EmbeddingAPIKey, payload)
	if err != nil {
		return nil, 0, err
	}
	var parsed struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, 0, fmt.Errorf("could not read the embedding API response")
	}
	out := make([][]float64, len(texts))
	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= len(out) {
			return nil, 0, fmt.Errorf("invalid embedding index returned: %d", item.Index)
		}
		out[item.Index] = item.Embedding
	}
	for i, embedding := range out {
		if len(embedding) == 0 {
			return nil, 0, fmt.Errorf("missing embedding for index %d", i)
		}
	}
	tokens := parsed.Usage.PromptTokens
	if tokens == 0 {
		tokens = parsed.Usage.TotalTokens
	}
	return out, tokens, nil
}

func postJSON(ctx context.Context, endpoint, apiKey string, payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := localHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the embedding server")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read the embedding response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("embedding server returned %s", resp.Status)
	}
	return body, nil
}
