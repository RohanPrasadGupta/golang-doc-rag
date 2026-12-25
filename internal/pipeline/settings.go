package pipeline

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const HeaderName = "X-Pipeline-Settings"

const (
	ModeLocal = "local"
	ModeAPI   = "api"

	ProviderVoyage = "voyage"
	ProviderOpenAI = "openai"

	DefaultLocalEmbedURL   = "http://localhost:11434"
	DefaultLocalEmbedModel = "nomic-embed-text:latest"
	DefaultAPIEmbedModel   = "voyage-4-lite"
)

type Settings struct {
	EmbeddingMode     string `json:"embeddingMode"`
	EmbeddingProvider string `json:"embeddingProvider"`
	EmbeddingBaseURL  string `json:"embeddingBaseUrl"`
	EmbeddingAPIKey   string `json:"embeddingApiKey"`
	EmbeddingModel    string `json:"embeddingModel"`
	StorageMode       string `json:"storageMode"`
}

func DefaultSettings() Settings {
	return Settings{
		EmbeddingMode:     ModeAPI,
		EmbeddingProvider: ProviderVoyage,
		EmbeddingModel:    DefaultAPIEmbedModel,
		StorageMode:       ModeAPI,
	}
}

func FromRequest(r *http.Request) (Settings, error) {
	raw := strings.TrimSpace(r.Header.Get(HeaderName))
	if raw == "" {
		return DefaultSettings(), nil
	}
	var settings Settings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return Settings{}, fmt.Errorf("invalid pipeline settings")
	}
	return settings.Normalized()
}

func (s Settings) Normalized() (Settings, error) {
	out := DefaultSettings()
	out.EmbeddingModel = strings.TrimSpace(s.EmbeddingModel)
	if mode := strings.ToLower(strings.TrimSpace(s.EmbeddingMode)); mode != "" {
		out.EmbeddingMode = mode
	}
	if provider := strings.ToLower(strings.TrimSpace(s.EmbeddingProvider)); provider != "" {
		out.EmbeddingProvider = provider
	}
	out.EmbeddingBaseURL = strings.TrimSpace(s.EmbeddingBaseURL)
	out.EmbeddingAPIKey = strings.TrimSpace(s.EmbeddingAPIKey)
	if mode := strings.ToLower(strings.TrimSpace(s.StorageMode)); mode != "" {
		out.StorageMode = mode
	}

	switch out.EmbeddingMode {
	case ModeLocal, ModeAPI:
	default:
		return Settings{}, fmt.Errorf("embedding mode must be local or api")
	}
	switch out.StorageMode {
	case ModeLocal, ModeAPI:
	default:
		return Settings{}, fmt.Errorf("storage mode must be local or api")
	}

	if out.EmbeddingMode == ModeLocal {
		if out.EmbeddingBaseURL == "" {
			out.EmbeddingBaseURL = DefaultLocalEmbedURL
		}
		if out.EmbeddingModel == "" {
			out.EmbeddingModel = DefaultLocalEmbedModel
		}
		parsed, err := url.Parse(out.EmbeddingBaseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return Settings{}, fmt.Errorf("local embedding base URL must be an http or https URL")
		}
		out.EmbeddingBaseURL = strings.TrimSuffix(strings.TrimRight(out.EmbeddingBaseURL, "/"), "/v1")
		return out, nil
	}

	switch out.EmbeddingProvider {
	case ProviderVoyage, ProviderOpenAI:
	default:
		return Settings{}, fmt.Errorf("embedding provider must be voyage or openai")
	}
	if out.EmbeddingProvider == ProviderOpenAI {
		if out.EmbeddingBaseURL == "" {
			out.EmbeddingBaseURL = "https://api.openai.com/v1"
		}
		parsed, err := url.Parse(out.EmbeddingBaseURL)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return Settings{}, fmt.Errorf("embedding base URL must be an http or https URL")
		}
		out.EmbeddingBaseURL = strings.TrimRight(out.EmbeddingBaseURL, "/")
		if out.EmbeddingAPIKey == "" {
			return Settings{}, fmt.Errorf("embedding API key is required for an OpenAI-compatible API")
		}
	}
	if out.EmbeddingModel == "" {
		if out.EmbeddingProvider == ProviderVoyage {
			out.EmbeddingModel = DefaultAPIEmbedModel
		} else {
			out.EmbeddingModel = "text-embedding-3-small"
		}
	}
	return out, nil
}

func IsLocalPath(path string) bool {
	return strings.HasPrefix(path, "local://")
}

func MatchesStorage(path, mode string) bool {
	if mode == ModeLocal {
		return IsLocalPath(path)
	}
	return !IsLocalPath(path)
}
