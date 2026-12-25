package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/usage"
)

const (
	ModeOnline = "online"
	ModeLocal  = "local"

	ProviderOpenAI    = "openai"
	ProviderAnthropic = "anthropic"

	DefaultOpenAIBaseURL    = "https://api.openai.com/v1"
	DefaultAnthropicBaseURL = "https://api.anthropic.com"
	DefaultLocalBaseURL     = "http://localhost:11434/v1"

	maxResponseBytes     = 2 << 20
	onlineRequestTimeout = 2 * time.Minute
	localRequestTimeout  = 4 * time.Minute
)

var (
	ErrInvalid = errors.New("invalid LLM connection")
)

type Connection struct {
	Mode     string `json:"mode"`
	Provider string `json:"provider"`
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"apiKey"`
	Model    string `json:"model"`
}

type Client struct {
	httpClient *http.Client
}

func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{Timeout: localRequestTimeout},
	}
}

func (c Connection) Normalized() (Connection, error) {
	return c.normalize(true)
}

func (c Connection) normalize(requireModel bool) (Connection, error) {
	out := Connection{
		Mode:     strings.ToLower(strings.TrimSpace(c.Mode)),
		Provider: strings.ToLower(strings.TrimSpace(c.Provider)),
		BaseURL:  strings.TrimSpace(c.BaseURL),
		APIKey:   strings.TrimSpace(c.APIKey),
		Model:    strings.TrimSpace(c.Model),
	}

	switch out.Mode {
	case ModeOnline, ModeLocal:
	default:
		return Connection{}, fmt.Errorf("%w: mode must be online or local", ErrInvalid)
	}

	if out.Mode == ModeLocal {
		if out.Provider == "" {
			out.Provider = ProviderOpenAI
		}
		if out.BaseURL == "" {
			out.BaseURL = DefaultLocalBaseURL
		}
	} else {
		if out.Provider == "" {
			return Connection{}, fmt.Errorf("%w: provider is required for an online API", ErrInvalid)
		}
		if out.APIKey == "" {
			return Connection{}, fmt.Errorf("%w: API key is required for an online API", ErrInvalid)
		}
		if out.BaseURL == "" {
			if out.Provider == ProviderAnthropic {
				out.BaseURL = DefaultAnthropicBaseURL
			} else {
				out.BaseURL = DefaultOpenAIBaseURL
			}
		}
	}

	switch out.Provider {
	case ProviderOpenAI, ProviderAnthropic:
	default:
		return Connection{}, fmt.Errorf("%w: provider must be openai or anthropic", ErrInvalid)
	}

	if requireModel && out.Model == "" {
		return Connection{}, fmt.Errorf("%w: model is required", ErrInvalid)
	}

	parsed, err := url.Parse(out.BaseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return Connection{}, fmt.Errorf("%w: base URL must be an http or https URL", ErrInvalid)
	}
	out.BaseURL = strings.TrimRight(out.BaseURL, "/")
	if out.Provider == ProviderOpenAI && !strings.HasSuffix(out.BaseURL, "/v1") {
		out.BaseURL += "/v1"
	}
	if out.Provider == ProviderAnthropic {
		out.BaseURL = strings.TrimSuffix(out.BaseURL, "/v1")
	}
	return out, nil
}

func (c *Client) Test(ctx context.Context, conn Connection) (string, error) {
	normalized, err := conn.Normalized()
	if err != nil {
		return "", err
	}
	return c.Complete(ctx, normalized, "You are a connection tester.", "Reply with the single word OK.", 32)
}

func (c *Client) ListModels(ctx context.Context, conn Connection) ([]string, error) {
	normalized, err := conn.normalize(false)
	if err != nil {
		return nil, err
	}
	if normalized.Provider == ProviderAnthropic {
		return c.listAnthropicModels(ctx, normalized)
	}
	return c.listOpenAIModels(ctx, normalized)
}

func (c *Client) Complete(ctx context.Context, conn Connection, system, user string, maxTokens int) (string, error) {
	text, _, err := c.CompleteWithUsage(ctx, conn, system, user, maxTokens)
	return text, err
}

func (c *Client) CompleteWithUsage(ctx context.Context, conn Connection, system, user string, maxTokens int) (string, usage.Counts, error) {
	normalized, err := conn.Normalized()
	if err != nil {
		return "", usage.Counts{}, err
	}
	if maxTokens < 16 {
		maxTokens = 16
	}
	var text string
	var counts usage.Counts
	if normalized.Provider == ProviderAnthropic {
		text, counts, err = c.completeAnthropic(ctx, normalized, system, user, maxTokens)
	} else {
		text, counts, err = c.completeOpenAI(ctx, normalized, system, user, maxTokens)
	}
	if err != nil {
		return "", usage.Counts{}, err
	}
	return text, usage.Fill(counts, system+"\n"+user, text), nil
}

func (c *Client) completeOpenAI(ctx context.Context, conn Connection, system, user string, maxTokens int) (string, usage.Counts, error) {
	payload := map[string]any{
		"model": conn.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"max_tokens": maxTokens,
	}
	body, err := c.doJSON(ctx, http.MethodPost, conn.BaseURL+"/chat/completions", conn, payload)
	if err != nil {
		return "", usage.Counts{}, err
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
		Error           *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", usage.Counts{}, fmt.Errorf("could not read the model response")
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", usage.Counts{}, errors.New(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return "", usage.Counts{}, errors.New("the model returned an empty response")
	}
	counts := usage.Counts{
		Sent:     parsed.Usage.PromptTokens,
		Received: parsed.Usage.CompletionTokens,
	}
	if counts.Sent == 0 {
		counts.Sent = parsed.PromptEvalCount
	}
	if counts.Received == 0 {
		counts.Received = parsed.EvalCount
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), counts, nil
}

func (c *Client) completeAnthropic(ctx context.Context, conn Connection, system, user string, maxTokens int) (string, usage.Counts, error) {
	payload := map[string]any{
		"model":      conn.Model,
		"max_tokens": maxTokens,
		"system":     system,
		"messages": []map[string]string{
			{"role": "user", "content": user},
		},
	}
	body, err := c.doJSON(ctx, http.MethodPost, conn.BaseURL+"/v1/messages", conn, payload)
	if err != nil {
		return "", usage.Counts{}, err
	}

	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", usage.Counts{}, fmt.Errorf("could not read the model response")
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", usage.Counts{}, errors.New(parsed.Error.Message)
	}
	var text strings.Builder
	for _, block := range parsed.Content {
		if block.Type == "text" || block.Text != "" {
			text.WriteString(block.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", usage.Counts{}, errors.New("the model returned an empty response")
	}
	return strings.TrimSpace(text.String()), usage.Counts{
		Sent:     parsed.Usage.InputTokens,
		Received: parsed.Usage.OutputTokens,
	}, nil
}

func (c *Client) listOpenAIModels(ctx context.Context, conn Connection) ([]string, error) {
	body, err := c.doJSON(ctx, http.MethodGet, conn.BaseURL+"/models", conn, nil)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("could not read the model list")
	}
	models := make([]string, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, nil
}

func (c *Client) listAnthropicModels(ctx context.Context, conn Connection) ([]string, error) {
	body, err := c.doJSON(ctx, http.MethodGet, conn.BaseURL+"/v1/models", conn, nil)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("could not read the model list")
	}
	models := make([]string, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, nil
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, conn Connection, payload any) ([]byte, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}

	timeout := onlineRequestTimeout
	if conn.Mode == ModeLocal {
		timeout = localRequestTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("%w: base URL is invalid", ErrInvalid)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if conn.Provider == ProviderAnthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
		if conn.APIKey != "" {
			req.Header.Set("x-api-key", conn.APIKey)
		}
	} else if conn.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+conn.APIKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, modelRequestError(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("could not read the model response")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("model server returned %s: %s", resp.Status, providerError(body))
	}
	return body, nil
}

func modelRequestError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("the model took too long to respond")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("the model took too long to respond")
	}
	return fmt.Errorf("could not reach the model server")
}

func providerError(body []byte) string {
	var parsed struct {
		Error any `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		switch value := parsed.Error.(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		case map[string]any:
			if message, ok := value["message"].(string); ok && strings.TrimSpace(message) != "" {
				return strings.TrimSpace(message)
			}
		}
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "request failed"
	}
	if len(text) > 240 {
		return text[:240]
	}
	return text
}
