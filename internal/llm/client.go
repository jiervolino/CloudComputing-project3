package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// ParsedQuery represents the structured NewsAPI parameters extracted by the LLM
type ParsedQuery struct {
	Topic       string `json:"topic"`
	Days        int    `json:"days"`
	MaxArticles int    `json:"max_articles"`
	Intent      string `json:"intent"` // e.g. "list", "favorite", "summary"
}

// rawParsedQuery handles small-model quirks where integers may be returned as strings
type rawParsedQuery struct {
	Topic       string `json:"topic"`
	Days        any    `json:"days"`
	MaxArticles any    `json:"max_articles"`
	Intent      string `json:"intent"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
	Format   string        `json:"format,omitempty"`
}

type chatResponse struct {
	Message chatMessage `json:"message"`
}

type Client struct {
	BaseURL    string
	Model      string
	HTTPClient *http.Client
}

func NewClient() *Client {
	baseURL := os.Getenv("OLLAMA_URL")
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}
	model := os.Getenv("OLLAMA_MODEL")
	if model == "" {
		model = "qwen2.5:0.5b"
	}
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Model:   model,
		HTTPClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// ParseNaturalLanguageQuery converts a user's natural language prompt into NewsAPI query fields
func (c *Client) ParseNaturalLanguageQuery(userPrompt string) (ParsedQuery, error) {
	systemPrompt := `Extract news search parameters from the user's question as JSON.
Keys: "topic" (string), "days" (integer ONLY, never words), "max_articles" (integer ONLY), "intent" ("favorite"|"summary"|"list").
Examples:
User: "What is my favorite news of the day on artificial intelligence?"
{"topic": "artificial intelligence", "days": 2, "max_articles": 5, "intent": "favorite"}
User: "Give me 3 recent news stories about space exploration this week."
{"topic": "space exploration", "days": 7, "max_articles": 3, "intent": "list"}
User: "Summarize recent cybersecurity news"
{"topic": "cybersecurity", "days": 5, "max_articles": 5, "intent": "summary"}`

	reqBody := chatRequest{
		Model: c.Model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Stream: false,
		Format: "json",
	}

	rawReply, err := c.sendChat(reqBody)
	if err != nil {
		return ParsedQuery{}, err
	}

	var raw rawParsedQuery
	if err := json.Unmarshal([]byte(rawReply), &raw); err != nil {
		return ParsedQuery{}, fmt.Errorf("failed to parse LLM JSON (%s): %w", rawReply, err)
	}

	parsed := ParsedQuery{
		Topic:       strings.TrimSpace(raw.Topic),
		Days:        coerceInt(raw.Days, 3),
		MaxArticles: coerceInt(raw.MaxArticles, 5),
		Intent:      strings.TrimSpace(strings.ToLower(raw.Intent)),
	}

	// Guardrails for small model outputs & NewsAPI free-tier 24h delay
	if parsed.Topic == "" {
		parsed.Topic = userPrompt
	}
	if parsed.Days < 2 {
		parsed.Days = 2
	}
	if parsed.Days > 30 {
		parsed.Days = 30
	}
	if parsed.MaxArticles <= 0 {
		parsed.MaxArticles = 5
	}
	if parsed.MaxArticles > 10 {
		parsed.MaxArticles = 10
	}
	if parsed.Intent == "" {
		parsed.Intent = "list"
	}

	return parsed, nil
}

// coerceInt safely converts numeric or text values (like "this week" or "7") into an integer
func coerceInt(val any, defaultVal int) int {
	switch v := val.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		if strings.Contains(s, "week") {
			return 7
		}
		if strings.Contains(s, "month") {
			return 30
		}
		if strings.Contains(s, "today") || strings.Contains(s, "day") {
			return 2
		}
	}
	return defaultVal
}

// SynthesizeAnswer generates a natural-language response (e.g., picking the favorite news of the day) from retrieved articles
func (c *Client) SynthesizeAnswer(userPrompt string, articlesContext string) (string, error) {
	systemPrompt := `You are a concise, helpful news assistant. Answer the user's natural language question using ONLY the provided news articles. If they ask for the favorite or top news of the day, highlight the single most notable story and briefly explain why, then summarize the rest.`

	userMsg := fmt.Sprintf("User Question: %s\n\nRetrieved Articles:\n%s", userPrompt, articlesContext)

	reqBody := chatRequest{
		Model: c.Model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userMsg},
		},
		Stream: false,
	}

	return c.sendChat(reqBody)
}

func (c *Client) sendChat(reqBody chatRequest) (string, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	resp, err := c.HTTPClient.Post(c.BaseURL+"/api/chat", "application/json", bytes.NewBuffer(payload))
	if err != nil {
		return "", fmt.Errorf("ollama connection error: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var chatResp chatResponse
	if err := json.Unmarshal(bodyBytes, &chatResp); err != nil {
		return "", err
	}

	return strings.TrimSpace(chatResp.Message.Content), nil
}
