package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	voyageEmbeddingsURL = "https://api.voyageai.com/v1/embeddings"
	defaultModel        = "voyage-4-lite"
	maxBatchSize        = 128
)

const (
	InputTypeDocument = "document"
	InputTypeQuery    = "query"
)

var httpClient = &http.Client{
	Timeout: 60 * time.Second,
}

type voyageEmbeddingRequest struct {
	Input     []string `json:"input"`
	Model     string   `json:"model"`
	InputType string   `json:"input_type,omitempty"`
}

type voyageEmbeddingData struct {
	Embedding []float64 `json:"embedding"`
	Index     int       `json:"index"`
}

type voyageEmbeddingResponse struct {
	Data  []voyageEmbeddingData `json:"data"`
	Usage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

// EmbedTexts embeds texts with Voyage. inputType should be InputTypeDocument or InputTypeQuery.
func EmbedTexts(ctx context.Context, texts []string, inputType string) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}

	embeddings, _, err := EmbedTextsKeyed(ctx, texts, inputType, "", "")
	return embeddings, err
}

func EmbedTextsKeyed(ctx context.Context, texts []string, inputType, apiKey, model string) ([][]float64, int, error) {
	if len(texts) == 0 {
		return nil, 0, nil
	}

	voyageAPIKey := strings.TrimSpace(apiKey)
	if voyageAPIKey == "" {
		voyageAPIKey = os.Getenv("VOYAGE_API_KEY")
	}
	if voyageAPIKey == "" {
		return nil, 0, errors.New("VOYAGE_API_KEY is not set")
	}
	if strings.TrimSpace(model) == "" {
		model = defaultModel
	}

	if inputType == "" {
		inputType = InputTypeDocument
	}

	all := make([][]float64, len(texts))
	totalTokens := 0

	for start := 0; start < len(texts); start += maxBatchSize {
		end := start + maxBatchSize
		if end > len(texts) {
			end = len(texts)
		}

		batch, tokens, err := embedBatch(ctx, voyageAPIKey, model, texts[start:end], inputType)
		if err != nil {
			return nil, 0, err
		}

		copy(all[start:end], batch)
		totalTokens += tokens
	}

	return all, totalTokens, nil
}

func embedBatch(ctx context.Context, apiKey, model string, texts []string, inputType string) ([][]float64, int, error) {
	requestBody := voyageEmbeddingRequest{
		Input:     texts,
		Model:     model,
		InputType: inputType,
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		voyageEmbeddingsURL,
		bytes.NewBuffer(body),
	)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, fmt.Errorf(
			"voyage embedding request failed with status: %s",
			resp.Status,
		)
	}

	var response voyageEmbeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return nil, 0, fmt.Errorf("decode embedding response: %w", err)
	}

	embeddings := make([][]float64, len(texts))
	for _, item := range response.Data {
		if item.Index < 0 || item.Index >= len(embeddings) {
			return nil, 0, fmt.Errorf(
				"invalid embedding index returned: %d",
				item.Index,
			)
		}
		embeddings[item.Index] = item.Embedding
	}

	for i, emb := range embeddings {
		if emb == nil {
			return nil, 0, fmt.Errorf("missing embedding for index %d", i)
		}
	}

	return embeddings, response.Usage.TotalTokens, nil
}
