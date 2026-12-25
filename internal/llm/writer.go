package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

const (
	MinWordCount           = 50
	DefaultWordCount       = 500
	MaxWordCount           = 2000
	UnlimitedWordCount     = 0
	MaxAdditionalDocuments = 4
	maxSourceChars         = 40000
	maxPrimarySourceChars  = 10000
	maxExtraSourceChars    = 4000
	maxCombinedSourceChars = 18000
	unlimitedMaxTokens     = 8192
	minDraftMaxTokens      = 2048
	maxDraftMaxTokens      = 8192
)

var documentTypes = map[string]string{
	"application": "application letter",
	"motivation":  "motivation letter",
	"cover":       "cover letter",
	"rephrase":    "rephrased passage",
	"studyplan":   "study plan",
	"custom":      "custom document",
}

type WordSwap struct {
	Original string   `json:"original"`
	Options  []string `json:"options"`
}

type LineSuggestion struct {
	Original    string     `json:"original"`
	Paraphrases []string   `json:"paraphrases"`
	Adjectives  []WordSwap `json:"adjectives"`
	Verbs       []WordSwap `json:"verbs"`
}

type WriteRequest struct {
	DocumentType        string   `json:"documentType"`
	SourceText          string   `json:"sourceText"`
	AdditionalDocuments []string `json:"additionalDocuments,omitempty"`
	WordCount           int      `json:"wordCount"`
	Instructions        string   `json:"instructions"`
	Role                string   `json:"role"`
	Company             string   `json:"company"`
	Recipient           string   `json:"recipient"`
	Tone                string   `json:"tone"`
}

func (r WriteRequest) Validate() error {
	if _, ok := documentTypes[strings.TrimSpace(r.DocumentType)]; !ok {
		return fmt.Errorf("%w: choose a document type", ErrInvalid)
	}
	if strings.TrimSpace(r.SourceText) == "" {
		return fmt.Errorf("%w: upload a PDF or paste the source text", ErrInvalid)
	}
	if r.WordCount != UnlimitedWordCount && (r.WordCount < MinWordCount || r.WordCount > MaxWordCount) {
		return fmt.Errorf("%w: word count must be between %d and %d, or 0 for no limit", ErrInvalid, MinWordCount, MaxWordCount)
	}
	if strings.TrimSpace(r.Instructions) == "" {
		return fmt.Errorf("%w: instructions are required", ErrInvalid)
	}
	if len(r.AdditionalDocuments) > MaxAdditionalDocuments {
		return fmt.Errorf("%w: upload at most %d additional documents", ErrInvalid, MaxAdditionalDocuments)
	}
	return nil
}

func (r WriteRequest) WithFallbackSource() WriteRequest {
	if strings.TrimSpace(r.SourceText) != "" || len(r.AdditionalDocuments) == 0 {
		return r
	}
	r.SourceText = r.AdditionalDocuments[0]
	r.AdditionalDocuments = append([]string{}, r.AdditionalDocuments[1:]...)
	return r
}

func WriterSystemPrompt() string {
	return `You write or rephrase documents for a job or study application, including letters, study plans, and other requested documents.

Rules:
- Use only the supplied source documents and the user's notes.
- Do not invent employers, degrees, dates, skills, courses, or achievements that are not in the source.
- If a word count is given, treat it as the maximum length and stay close to it.
- If no word count is given, write a complete document at a natural length.
- Finish every sentence. Do not stop mid-sentence or leave the document incomplete.
- Write like a careful person, not like a chatbot. Use plain, specific wording, mixed sentence lengths, and a natural voice.
- Avoid stock AI phrasing such as "I am thrilled", "passionate about", "delve", "tapestry", "landscape", "furthermore", "in conclusion", "it's important to note", "I am writing to express", and overly polished filler.
- Do not use markdown fences, headings labels, or a preamble.
- Return only the finished document text.`
}

func WriterSuggestionSystemPrompt() string {
	return `You help a writer keep a draft sounding human.

Return JSON only, with this shape:
{"lines":[{"original":"...","paraphrases":["...","..."],"adjectives":[{"original":"...","options":["...","..."]}],"verbs":[{"original":"...","options":["...","..."]}]}]}

Rules:
- Choose 4 to 8 lines from the draft that sound generic, stiff, or machine-written.
- For each line, give 1 or 2 paraphrases that keep the same facts and meaning.
- Suggest replacement adjectives and verbs only when those words actually appear in the line.
- Prefer plain, specific wording over polished AI phrasing.
- Do not invent employers, degrees, dates, skills, courses, or achievements.
- Do not wrap the JSON in markdown.`
}

func WriterSuggestionUserPrompt(draft string) string {
	text := strings.TrimSpace(draft)
	if len(text) > maxSourceChars {
		text = text[:maxSourceChars]
	}
	return "Draft:\n" + text
}

func ParseWriterSuggestions(raw string) []LineSuggestion {
	payload := extractJSONObject(raw)
	if payload == "" {
		return nil
	}
	var parsed struct {
		Lines []LineSuggestion `json:"lines"`
	}
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		return nil
	}
	out := make([]LineSuggestion, 0, len(parsed.Lines))
	for _, line := range parsed.Lines {
		original := strings.TrimSpace(line.Original)
		if original == "" {
			continue
		}
		item := LineSuggestion{
			Original:    original,
			Paraphrases: cleanPhrases(line.Paraphrases, 2),
			Adjectives:  cleanSwaps(line.Adjectives, original),
			Verbs:       cleanSwaps(line.Verbs, original),
		}
		if len(item.Paraphrases) == 0 && len(item.Adjectives) == 0 && len(item.Verbs) == 0 {
			continue
		}
		out = append(out, item)
		if len(out) == 8 {
			break
		}
	}
	return out
}

func extractJSONObject(raw string) string {
	text := strings.TrimSpace(raw)
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return ""
	}
	return text[start : end+1]
}

func cleanPhrases(values []string, limit int) []string {
	out := make([]string, 0, limit)
	seen := map[string]struct{}{}
	for _, value := range values {
		text := strings.TrimSpace(value)
		if text == "" {
			continue
		}
		key := strings.ToLower(text)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, text)
		if len(out) == limit {
			break
		}
	}
	return out
}

func cleanSwaps(values []WordSwap, line string) []WordSwap {
	out := make([]WordSwap, 0, len(values))
	lowerLine := strings.ToLower(line)
	for _, swap := range values {
		original := strings.TrimSpace(swap.Original)
		if original == "" || !strings.Contains(lowerLine, strings.ToLower(original)) {
			continue
		}
		options := cleanPhrases(swap.Options, 3)
		if len(options) == 0 {
			continue
		}
		out = append(out, WordSwap{Original: original, Options: options})
		if len(out) == 4 {
			break
		}
	}
	return out
}

func clipText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit > 0 && len(text) > limit {
		return text[:limit]
	}
	return text
}

func WriterUserPrompt(req WriteRequest) string {
	source := clipText(req.SourceText, maxPrimarySourceChars)
	remaining := maxCombinedSourceChars - len(source)
	if remaining < 0 {
		remaining = 0
	}
	kind := documentTypes[strings.TrimSpace(req.DocumentType)]
	var b strings.Builder
	fmt.Fprintf(&b, "Document type: %s\n", kind)
	if req.WordCount <= UnlimitedWordCount {
		b.WriteString("Word count: no limit. Write a complete document and finish every sentence.\n")
	} else {
		fmt.Fprintf(&b, "Maximum word count: %d\n", req.WordCount)
		fmt.Fprintf(&b, "Target word count: about %d words, and do not exceed %d words.\n", req.WordCount, req.WordCount)
	}
	fmt.Fprintf(&b, "Instructions: %s\n", strings.TrimSpace(req.Instructions))
	if value := strings.TrimSpace(req.Role); value != "" {
		fmt.Fprintf(&b, "Role or program: %s\n", value)
	}
	if value := strings.TrimSpace(req.Company); value != "" {
		fmt.Fprintf(&b, "Company or institution: %s\n", value)
	}
	if value := strings.TrimSpace(req.Recipient); value != "" {
		fmt.Fprintf(&b, "Recipient: %s\n", value)
	}
	if value := strings.TrimSpace(req.Tone); value != "" {
		fmt.Fprintf(&b, "Tone: %s\n", value)
	}
	b.WriteString("\nSource document:\n")
	b.WriteString(source)
	for i, document := range req.AdditionalDocuments {
		limit := maxExtraSourceChars
		if remaining < limit {
			limit = remaining
		}
		text := clipText(document, limit)
		if text == "" {
			continue
		}
		remaining -= len(text)
		fmt.Fprintf(&b, "\n\nAdditional document %d:\n%s", i+1, text)
	}
	return b.String()
}

func MaxTokensForWordCount(wordCount int) int {
	if wordCount <= UnlimitedWordCount {
		return unlimitedMaxTokens
	}
	tokens := wordCount*5 + 1536
	if tokens < minDraftMaxTokens {
		return minDraftMaxTokens
	}
	if tokens > maxDraftMaxTokens {
		return maxDraftMaxTokens
	}
	return tokens
}

func MaxTokensForSuggestions() int {
	return 3200
}

func CountWords(text string) int {
	count := 0
	inWord := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			inWord = false
			continue
		}
		if !inWord {
			count++
			inWord = true
		}
	}
	return count
}
