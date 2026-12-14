package test

import (
	"os"
	"strings"
	"testing"
	"time"

	"news-fetcher/internal/llm"
)

func TestLLMQueryParsing(t *testing.T) {
	if os.Getenv("RUN_LLM_TESTS") != "true" {
		t.Skip("Live LLM testing is disabled")
	}

	client := llm.NewClient()

	tests := []struct {
		name   string
		prompt string
		topics []string
		days   int
		max    int
		intent string
	}{
		// Standard queries
		{"Standard 1", "Give me 4 articles about robotics from the past 6 days",
			[]string{"robotics"}, 6, 4, "list"},
		{"Standard 2", "Show me 3 news stories about climate change from the last 10 days",
			[]string{"climate change"}, 10, 3, "list"},
		{"Standard 3", "Find 2 articles about Microsoft from the past 4 days",
			[]string{"microsoft"}, 4, 2, "list"},
		{"Standard 4", "Give me 6 space exploration articles from the last 14 days",
			[]string{"space exploration"}, 14, 6, "list"},
		{"Standard 5", "Show me 4 articles about healthcare from the past 8 days",
			[]string{"healthcare", "health care"}, 8, 4, "list"},
		{"Standard 6", "Find 7 news stories about solar energy from the last 12 days",
			[]string{"solar energy", "solar power"}, 12, 7, "list"},

		// Natural-language variations
		{"Variation 1", "What's happening with AI this week? Give me three stories.",
			[]string{"ai", "artificial intelligence"}, 7, 3, "list"},
		{"Variation 2", "Catch me up on the latest news about Google",
			[]string{"google"}, 2, 5, "list"},
		{"Variation 3", "I'd like to read two stories about inflation from this month",
			[]string{"inflation"}, 30, 2, "list"},
		{"Variation 4", "Can you find me four stories about EVs this week?",
			[]string{"ev", "evs", "electric vehicles"}, 7, 4, "list"},

		// Intent classification
		{"Intent 1", "Summarize semiconductor news from the past 6 days",
			[]string{"semiconductors", "semiconductor"}, 6, 5, "summary"},
		{"Intent 2", "Summarize 3 articles about biotechnology from this week",
			[]string{"biotechnology", "biotech"}, 7, 3, "summary"},
		{"Intent 3", "What is the most interesting robotics story this week?",
			[]string{"robotics"}, 7, 5, "favorite"},
		{"Intent 4", "Pick the best news story about renewable energy this month",
			[]string{"renewable energy"}, 30, 5, "favorite"},

		// Default values
		{"Default 1", "Show me news about Amazon",
			[]string{"amazon"}, 3, 5, "list"},
		{"Default 2", "Give me 2 stories about aviation",
			[]string{"aviation"}, 3, 2, "list"},
		{"Default 3", "Show me agriculture news from the past 9 days",
			[]string{"agriculture"}, 9, 5, "list"},

		// Boundary conditions
		{"Boundary 1", "Show me 3 NASA articles from today",
			[]string{"nasa"}, 2, 3, "list"},
		{"Boundary 2", "Give me 20 articles about technology from this week",
			[]string{"technology", "tech"}, 7, 10, "list"},
		{"Boundary 3", "Find 4 articles about economics from the past 60 days",
			[]string{"economics", "economy"}, 30, 4, "list"},
	}

	var topicCorrect, daysCorrect, maxCorrect int
	var intentCorrect, fullyCorrect, successful int
	var totalDuration time.Duration

	batchStart := time.Now()

	t.Logf("Testing model: %s", client.Model)
	t.Logf("Number of prompts: %d", len(tests))

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			result, err := client.ParseNaturalLanguageQuery(tc.prompt)
			duration := time.Since(start)
			totalDuration += duration

			t.Logf("Prompt: %s", tc.prompt)
			t.Logf("Latency: %.3f seconds", duration.Seconds())

			if err != nil {
				t.Errorf("LLM request failed: %v", err)
				return
			}

			successful++

			topicOK := false
			for _, accepted := range tc.topics {
				if strings.EqualFold(
					strings.TrimSpace(result.Topic), accepted) {
					topicOK = true
					break
				}
			}

			daysOK := result.Days == tc.days
			maxOK := result.MaxArticles == tc.max
			intentOK := result.Intent == tc.intent

			if topicOK {
				topicCorrect++
			}
			if daysOK {
				daysCorrect++
			}
			if maxOK {
				maxCorrect++
			}
			if intentOK {
				intentCorrect++
			}

			t.Logf("Actual:   Topic=%q Days=%d Max=%d Intent=%q",
				result.Topic, result.Days,
				result.MaxArticles, result.Intent)

			t.Logf("Expected: Topics=%v Days=%d Max=%d Intent=%q",
				tc.topics, tc.days, tc.max, tc.intent)

			t.Logf("Correct: Topic=%t Days=%t Max=%t Intent=%t",
				topicOK, daysOK, maxOK, intentOK)

			if topicOK && daysOK && maxOK && intentOK {
				fullyCorrect++
				t.Log("Result: PASS")
			} else {
				t.Error("Result: Parameter mismatch")
			}
		})
	}

	total := float64(len(tests))

	t.Log("========== LLM EVALUATION RESULTS ==========")
	t.Logf("Model: %s", client.Model)
	t.Logf("Total prompts: %d", len(tests))
	t.Logf("Successful requests: %d/%d", successful, len(tests))
	t.Logf("Topic accuracy: %.2f%%", 100*float64(topicCorrect)/total)
	t.Logf("Days accuracy: %.2f%%", 100*float64(daysCorrect)/total)
	t.Logf("Article count accuracy: %.2f%%", 100*float64(maxCorrect)/total)
	t.Logf("Intent accuracy: %.2f%%", 100*float64(intentCorrect)/total)
	t.Logf("Overall query accuracy: %.2f%%", 100*float64(fullyCorrect)/total)

	fieldCorrect := topicCorrect + daysCorrect + maxCorrect + intentCorrect
	t.Logf("Combined field accuracy: %.2f%%",
		100*float64(fieldCorrect)/(total*4))

	t.Logf("Average request latency: %.3f seconds",
		totalDuration.Seconds()/total)
	t.Logf("Total evaluation time: %.3f seconds",
		time.Since(batchStart).Seconds())
}
