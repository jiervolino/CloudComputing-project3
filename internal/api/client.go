package api

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Article struct {
	Title       string `json:"title"`
	Author      string `json:"author"`
	PublishedAt string `json:"publishedAt"`
	Description string `json:"description"`
	URL         string `json:"url"`
}

type NewsAPIResponse struct {
	Status       string    `json:"status"`
	TotalResults int       `json:"totalResults"`
	Articles     []Article `json:"articles"`
	Message      string    `json:"message,omitempty"`
}

var newsHTTPClient = &http.Client{
	Timeout: 15 * time.Second,
}

var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

func cleanDescription(description string) string {
	description = html.UnescapeString(description)
	description = htmlTagPattern.ReplaceAllString(description, " ")
	return strings.Join(strings.Fields(description), " ")
}

// FetchNewsWindow queries newsapi.org within an exact date range [fromDate, toDate]
func FetchNewsWindow(apiKey, topic, fromDate, toDate string, maxArticles int) ([]Article, error) {
	endpoint := "https://newsapi.org/v2/everything"
	params := url.Values{}
	params.Set("q", topic)
	params.Set("language", "en")
	params.Set("searchIn", "title,description")
	params.Set("sortBy", "publishedAt")

	if fromDate != "" {
		params.Add("from", fromDate)
	}
	if toDate != "" {
		params.Add("to", toDate)
	}
	if maxArticles < 1 {
		return []Article{}, nil
	}

	if maxArticles > 100 {
		maxArticles = 100
	}

	params.Set("pageSize", fmt.Sprintf("%d", maxArticles))

	request, err := http.NewRequest(
		http.MethodGet,
		endpoint+"?"+params.Encode(),
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create NewsAPI request: %w", err)
	}

	request.Header.Set("X-Api-Key", apiKey)

	resp, err := newsHTTPClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("NewsAPI connection error: %w", err)
	}
	defer resp.Body.Close()

	var apiResp NewsAPIResponse

	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to decode NewsAPI response: %w", err)
	}

	if resp.StatusCode != http.StatusOK || apiResp.Status != "ok" {
		return nil, fmt.Errorf(
			"NewsAPI error (HTTP %d): %s",
			resp.StatusCode,
			apiResp.Message,
		)
	}

	// Remove incomplete or unavailable articles.
	var validArticles []Article

	for _, article := range apiResp.Articles {
		if strings.TrimSpace(article.Title) == "" ||
			strings.TrimSpace(article.URL) == "" ||
			strings.EqualFold(strings.TrimSpace(article.Title), "[Removed]") {
			continue
		}

		if _, err := time.Parse(time.RFC3339, article.PublishedAt); err != nil {
			continue
		}

		article.Description = cleanDescription(article.Description)
		validArticles = append(validArticles, article)
	}

	return validArticles, nil
}
