package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizedRequiresOnlineKey(t *testing.T) {
	_, err := Connection{
		Mode:     ModeOnline,
		Provider: ProviderOpenAI,
		Model:    "gpt-4o-mini",
	}.Normalized()
	if err == nil {
		t.Fatal("expected online connection without API key to fail")
	}
}

func TestNormalizedAllowsLocalWithoutKey(t *testing.T) {
	conn, err := Connection{
		Mode:  ModeLocal,
		Model: "llama3.2",
	}.Normalized()
	if err != nil {
		t.Fatalf("local connection: %v", err)
	}
	if conn.BaseURL != DefaultLocalBaseURL {
		t.Fatalf("base URL %s", conn.BaseURL)
	}
}

func TestCompleteOpenAI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatal("missing bearer token")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "OK"}},
			},
		})
	}))
	defer server.Close()

	client := NewClient()
	text, err := client.Test(context.Background(), Connection{
		Mode:     ModeOnline,
		Provider: ProviderOpenAI,
		BaseURL:  server.URL + "/v1",
		APIKey:   "test-key",
		Model:    "demo",
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if text != "OK" {
		t.Fatalf("got %q", text)
	}
}

func TestListOpenAIModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Fatalf("path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": "llama3.2"}, {"id": "mistral"}},
		})
	}))
	defer server.Close()

	models, err := NewClient().ListModels(context.Background(), Connection{
		Mode:    ModeLocal,
		BaseURL: server.URL,
		Model:   "llama3.2",
	})
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 || models[0] != "llama3.2" {
		t.Fatalf("models %#v", models)
	}
}

func TestWriteRequestValidate(t *testing.T) {
	err := WriteRequest{
		DocumentType: "motivation",
		SourceText:   "Built APIs in Go.",
		WordCount:    250,
		Instructions: "Write a motivation letter for a backend role.",
	}.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if CountWords("one two three") != 3 {
		t.Fatal("word count")
	}
}

func TestWriterUserPromptIncludesAdditionalDocuments(t *testing.T) {
	prompt := WriterUserPrompt(WriteRequest{
		DocumentType:        "cover",
		SourceText:          "Built APIs in Go.",
		AdditionalDocuments: []string{"Job description asks for Go and SQL."},
		WordCount:           180,
		Instructions:        "Write a cover letter.",
	})
	if !strings.Contains(prompt, "Maximum word count: 180") {
		t.Fatalf("missing word count: %s", prompt)
	}
	if !strings.Contains(prompt, "Additional document 1:") || !strings.Contains(prompt, "Job description asks for Go and SQL.") {
		t.Fatalf("missing additional document: %s", prompt)
	}
}

func TestStudyPlanIsAValidDocumentType(t *testing.T) {
	err := WriteRequest{
		DocumentType: "studyplan",
		SourceText:   "The program covers algorithms and databases.",
		WordCount:    200,
		Instructions: "Write a weekly study plan.",
	}.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestWriterUserPromptTruncatesLongSources(t *testing.T) {
	prompt := WriterUserPrompt(WriteRequest{
		DocumentType: "motivation",
		SourceText:   strings.Repeat("cv ", 8000),
		AdditionalDocuments: []string{
			strings.Repeat("thesis ", 4000),
			strings.Repeat("notes ", 4000),
		},
		WordCount:    1000,
		Instructions: "Write a motivation letter.",
	})
	if strings.Count(prompt, "cv ") > 4000 {
		t.Fatal("primary source was not truncated")
	}
	if len(prompt) > maxCombinedSourceChars+800 {
		t.Fatalf("prompt too long: %d", len(prompt))
	}
}

func TestWriteRequestAllowsUnlimitedWordCount(t *testing.T) {
	err := WriteRequest{
		DocumentType: "motivation",
		SourceText:   "Built APIs in Go.",
		WordCount:    UnlimitedWordCount,
		Instructions: "Write a complete motivation letter.",
	}.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestWriterUserPromptUnlimitedWordCount(t *testing.T) {
	prompt := WriterUserPrompt(WriteRequest{
		DocumentType: "motivation",
		SourceText:   "Built APIs in Go.",
		WordCount:    UnlimitedWordCount,
		Instructions: "Write a complete motivation letter.",
	})
	if !strings.Contains(prompt, "Word count: no limit") {
		t.Fatalf("missing unlimited word count: %s", prompt)
	}
}

func TestMaxTokensForWordCountLeavesRoomToFinish(t *testing.T) {
	if MaxTokensForWordCount(500) < 2048 {
		t.Fatalf("500-word budget too small: %d", MaxTokensForWordCount(500))
	}
	if MaxTokensForWordCount(UnlimitedWordCount) != 8192 {
		t.Fatalf("unlimited budget %d", MaxTokensForWordCount(UnlimitedWordCount))
	}
}

func TestWriteRequestFallbackUsesAdditionalDocument(t *testing.T) {
	req := WriteRequest{
		DocumentType:        "motivation",
		AdditionalDocuments: []string{"CV details", "Publication list"},
		WordCount:           DefaultWordCount,
		Instructions:        "Write a motivation letter.",
	}.WithFallbackSource()
	if req.SourceText != "CV details" {
		t.Fatalf("source %q", req.SourceText)
	}
	if len(req.AdditionalDocuments) != 1 || req.AdditionalDocuments[0] != "Publication list" {
		t.Fatalf("extras %#v", req.AdditionalDocuments)
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestParseWriterSuggestions(t *testing.T) {
	raw := "```json\n{\"lines\":[{\"original\":\"I built a strong API.\",\"paraphrases\":[\"I wrote a solid API.\"],\"adjectives\":[{\"original\":\"strong\",\"options\":[\"solid\",\"clear\"]}],\"verbs\":[{\"original\":\"built\",\"options\":[\"wrote\",\"shipped\"]}]}]}\n```"
	lines := ParseWriterSuggestions(raw)
	if len(lines) != 1 {
		t.Fatalf("lines %#v", lines)
	}
	if lines[0].Paraphrases[0] != "I wrote a solid API." {
		t.Fatalf("paraphrase %#v", lines[0].Paraphrases)
	}
	if len(lines[0].Adjectives) != 1 || lines[0].Adjectives[0].Original != "strong" {
		t.Fatalf("adjectives %#v", lines[0].Adjectives)
	}
	if len(lines[0].Verbs) != 1 || lines[0].Verbs[0].Original != "built" {
		t.Fatalf("verbs %#v", lines[0].Verbs)
	}
}
