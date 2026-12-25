package claude

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/usage"
	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

var (
	clientOnce sync.Once
	client     anthropic.Client
	clientErr  error
)

func getClient() (anthropic.Client, error) {
	clientOnce.Do(func() {
		anthropicKey := os.Getenv("ANTHROPIC_API_KEY")
		if anthropicKey == "" {
			clientErr = errors.New("ANTHROPIC_API_KEY is not set")
			return
		}
		client = anthropic.NewClient(
			option.WithAPIKey(anthropicKey),
		)
	})
	return client, clientErr
}

func Query(ctx context.Context, query string, matchesText string) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	prompt := query + "\n\n" + "Here are the matched chunks of text: " + matchesText
	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 1024,
		System: []anthropic.TextBlockParam{
			{Text: `You are a document question-answering assistant. You must answer ONLY using the provided context below, which was retrieved from the user's uploaded documents.

			Rules:
			- If the context does not contain the information needed to answer the question, respond exactly: "I couldn't find anything about that in the uploaded documents."
			- Do NOT use any outside knowledge. Do NOT answer general questions, write code, or provide information that is not present in the context, even if you know the answer.
			- Only answer based on what is explicitly in the context.`},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	text := textFromMessage(message)
	return text, usage.Fill(usageFromMessage(message), prompt, text), nil
}

func QueryResumeExtraction(ctx context.Context, content string) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 4096,
		System: []anthropic.TextBlockParam{
			{Text: ExtractionSystem},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(content)),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	answer := textFromMessage(message)
	if strings.TrimSpace(answer) == "" {
		return "", usage.Counts{}, fmt.Errorf("Claude returned no text content")
	}

	cleaned := cleanJSONResponse(answer)
	return cleaned, usage.Fill(usageFromMessage(message), content, cleaned), nil
}

func cleanJSONResponse(input string) string {
	input = strings.TrimSpace(input)

	input = strings.TrimPrefix(input, "```json")
	input = strings.TrimPrefix(input, "```JSON")
	input = strings.TrimPrefix(input, "```")

	input = strings.TrimSuffix(input, "```")

	return strings.TrimSpace(input)
}

func QueryJDExtraction(ctx context.Context, content string) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 4096,
		System: []anthropic.TextBlockParam{
			{Text: JDExtractionSystem},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(content)),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	cleaned := cleanJSONResponse(textFromMessage(message))
	return cleaned, usage.Fill(usageFromMessage(message), content, cleaned), nil
}

func QueryJDScoring(ctx context.Context, userInformationJSON string, jd string) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	prompt := userInformationJSON + "\n\n" + jd
	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 4096,
		System: []anthropic.TextBlockParam{
			{Text: JDScoring},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	cleaned := cleanJSONResponse(textFromMessage(message))
	return cleaned, usage.Fill(usageFromMessage(message), prompt, cleaned), nil
}

func QueryJOBCoverLetter(ctx context.Context, userInformationJSON string, jd string) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	prompt := userInformationJSON + "\n\n" + jd
	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 4096,
		System: []anthropic.TextBlockParam{
			{Text: JOBCoverLetterSystem},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	cleaned := cleanJSONResponse(textFromMessage(message))
	return cleaned, usage.Fill(usageFromMessage(message), prompt, cleaned), nil
}

func QueryNewResume(
	ctx context.Context,
	userInformationJSON string,
	userUpdatesJSON string,
	jd string,
) (string, usage.Counts, error) {
	c, err := getClient()
	if err != nil {
		return "", usage.Counts{}, err
	}

	userPrompt := fmt.Sprintf(`
USER_INFORMATION:
%s

USER_UPDATES:
%s

JOB_DESCRIPTION:
%s

Generate the updated ATS-friendly resume in LaTeX.
`, userInformationJSON, userUpdatesJSON, jd)

	message, err := c.Messages.New(ctx, anthropic.MessageNewParams{
		MaxTokens: 4096,
		System: []anthropic.TextBlockParam{
			{Text: NEWResumeLatexBuilder},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(
				anthropic.NewTextBlock(userPrompt),
			),
		},
		Model: "claude-haiku-4-5",
	})
	if err != nil {
		return "", usage.Counts{}, fmt.Errorf("failed to query: %w", err)
	}

	cleaned := cleanLatexResponse(textFromMessage(message))
	return cleaned, usage.Fill(usageFromMessage(message), userPrompt, cleaned), nil
}

func cleanLatexResponse(input string) string {
	input = strings.TrimSpace(input)
	input = strings.TrimPrefix(input, "```latex")
	input = strings.TrimPrefix(input, "```tex")
	input = strings.TrimPrefix(input, "```")
	input = strings.TrimSuffix(input, "```")
	return strings.TrimSpace(input)
}

func textFromMessage(message *anthropic.Message) string {
	var answer string
	for _, block := range message.Content {
		if textBlock, ok := block.AsAny().(anthropic.TextBlock); ok {
			answer += textBlock.Text
		}
	}
	return answer
}

func usageFromMessage(message *anthropic.Message) usage.Counts {
	if message == nil {
		return usage.Counts{}
	}
	return usage.Counts{
		Sent:     int(message.Usage.InputTokens),
		Received: int(message.Usage.OutputTokens),
	}
}
