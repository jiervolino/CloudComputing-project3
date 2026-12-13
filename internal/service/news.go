package service

import (
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"news-fetcher/internal/api"
	"news-fetcher/internal/db"
	"news-fetcher/internal/llm"
)

type RequestJob struct {
	Topic  string
	Days   int
	Max    int
	APIKey string
}

// Cached search results remain fresh for one hour.
const cacheTTL = time.Hour

var topicLocks sync.Map

type NaturalLanguageJob struct {
	Prompt string
	APIKey string
}

type NaturalLanguageResponse struct {
	Parsed   llm.ParsedQuery
	Articles []db.CachedArticle
	Answer   string
}

type ProcessedArticleResult struct {
	Article db.CachedArticle
	Err     error
}

func normalizeTopic(topic string) string {
	return strings.ToLower(strings.Join(strings.Fields(topic), " "))
}

// ProcessNaturalLanguageQuery routes a natural-language question through the LLM -> Cache/NewsAPI -> LLM pipeline
func ProcessNaturalLanguageQuery(database *sql.DB, llmClient *llm.Client, job NaturalLanguageJob) (NaturalLanguageResponse, error) {
	// 1. Parse natural-language prompt into structured NewsAPI parameters via LLM
	parsed, err := llmClient.ParseNaturalLanguageQuery(job.Prompt)
	if err != nil {
		return NaturalLanguageResponse{}, fmt.Errorf("LLM query parsing error: %w", err)
	}
	parsed.Topic = normalizeTopic(parsed.Topic)

	// 2. Fetch articles via existing concurrent cache + NewsAPI pipeline
	articles, err := ProcessRequestConcurrent(database, RequestJob{
		Topic:  parsed.Topic,
		Days:   parsed.Days,
		Max:    parsed.MaxArticles,
		APIKey: job.APIKey,
	})
	if err != nil {
		return NaturalLanguageResponse{Parsed: parsed}, err
	}

	if len(articles) == 0 {
		return NaturalLanguageResponse{
			Parsed:   parsed,
			Articles: articles,
			Answer:   fmt.Sprintf("No recent articles were found for '%s' in the last %d day(s).", parsed.Topic, parsed.Days),
		}, nil
	}

	if parsed.Intent == "list" {
		var answer strings.Builder

		fmt.Fprintf(&answer, "Found %d articles about %s:\n\n",
			len(articles), parsed.Topic)

		for i, article := range articles {
			fmt.Fprintf(&answer, "%d. %s\n",
				i+1, article.Title)
		}

		return NaturalLanguageResponse{
			Parsed:   parsed,
			Articles: articles,
			Answer:   answer.String(),
		}, nil
	}

	// 3. Build concise article context for LLM synthesis
	var sb strings.Builder
	for i, a := range articles {
		fmt.Fprintf(&sb, "[%d] Title: %s | Published: %s | Description: %s\n",
			i+1, a.Title, a.PublishedAt.Format("2006-01-02"), a.Description)
	}

	answer, err := llmClient.SynthesizeAnswer(job.Prompt, sb.String())
	if err != nil || strings.TrimSpace(answer) == "" {
		answer = "An AI-generated answer is currently unavailable. " +
			"The retrieved news articles are listed below."
	}

	return NaturalLanguageResponse{
		Parsed:   parsed,
		Articles: articles,
		Answer:   answer,
	}, nil
}

// ProcessRequestConcurrent coordinates caching, network retrieval, and concurrent ingestion
func ProcessRequestConcurrent(database *sql.DB, job RequestJob) ([]db.CachedArticle, error) {
	job.Topic = normalizeTopic(job.Topic)

	if job.Topic == "" || job.Days < 1 || job.Max < 1 || job.Max > 100 {
		return nil, fmt.Errorf("invalid search parameters")
	}

	// Coordinate requests for the same topic.
	lockValue, _ := topicLocks.LoadOrStore(job.Topic, &sync.Mutex{})
	topicLock := lockValue.(*sync.Mutex)

	topicLock.Lock()
	defer topicLock.Unlock()

	cov, err := db.GetSearchCoverage(database, job.Topic)
	if err != nil {
		return nil, fmt.Errorf("read search history error: %w", err)
	}

	now := time.Now().UTC()
	today := time.Date(
		now.Year(), now.Month(), now.Day(),
		0, 0, 0, 0, time.UTC,
	)

	age := now.Sub(cov.LastQueriedAt)

	cacheFresh := !cov.LastQueriedAt.IsZero() &&
		age >= 0 &&
		age < cacheTTL &&
		!cov.LastQueriedAt.Before(today)

	cached, err := db.GetArticlesByTopicAndDate(
		database, job.Topic, job.Days, job.Max,
	)
	if err != nil {
		return nil, err
	}

	// Return cached results when the previous search
	// covers the requested date range and article count.
	if cacheFresh &&
		cov.DaysCovered >= job.Days &&
		(cov.LimitCovered >= job.Max || len(cached) >= job.Max) {

		for i := range cached {
			cached[i].Source = "CACHE"
		}

		return cached, nil
	}

	cachedURLMap := make(map[string]bool)
	for _, article := range cached {
		cachedURLMap[article.URL] = true
	}

	// Retrieve the expanded search window.
	// SQLite prevents duplicate records.
	fromDate := today.AddDate(
		0, 0, -(job.Days - 1),
	).Format(time.RFC3339)

	freshArticles, err := api.FetchNewsWindow(
		job.APIKey,
		job.Topic,
		fromDate,
		now.Format(time.RFC3339),
		job.Max,
	)
	if err != nil {
		return nil, fmt.Errorf("api error: %w", err)
	}

	// Preserve concurrent article ingestion.
	if len(freshArticles) > 0 {
		if err := ingestArticlesConcurrently(
			database, job.Topic, freshArticles,
		); err != nil {
			return nil, err
		}
	}

	// Record the coverage of the successful API request.
	if err := db.UpdateSearchCoverage(
		database, job.Topic, job.Days, job.Max,
	); err != nil {
		return nil, fmt.Errorf(
			"failed to update search coverage: %w", err,
		)
	}

	allArticles, err := db.GetArticlesByTopicAndDate(
		database, job.Topic, job.Days, job.Max,
	)
	if err != nil {
		return nil, err
	}

	for i := range allArticles {
		if cachedURLMap[allArticles[i].URL] {
			allArticles[i].Source = "CACHE"
		} else {
			allArticles[i].Source = "API"
		}
	}

	return allArticles, nil
}

// ingestArticlesConcurrently implements a Worker Pool with Pipeline & Fan-In / Fan-Out
func ingestArticlesConcurrently(database *sql.DB, topic string, raw []api.Article) error {
	numWorkers := 4
	if len(raw) < numWorkers {
		numWorkers = len(raw)
	}

	rawQueue := make(chan api.Article, len(raw))
	resultsChan := make(chan ProcessedArticleResult, len(raw))
	var wg sync.WaitGroup

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range rawQueue {
				parsedTime, parseErr := time.Parse(time.RFC3339, item.PublishedAt)
				if parseErr != nil {
					continue
				}

				resultsChan <- ProcessedArticleResult{
					Article: db.CachedArticle{
						Topic:       topic,
						Title:       item.Title,
						Author:      item.Author,
						PublishedAt: parsedTime,
						Description: item.Description,
						URL:         item.URL,
					},
				}
			}
		}()
	}

	for _, item := range raw {
		rawQueue <- item
	}
	close(rawQueue)

	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	var firstErr error

	for res := range resultsChan {
		if res.Err != nil {
			if firstErr == nil {
				firstErr = res.Err
			}
			continue
		}

		a := res.Article

		err := db.SaveArticle(
			database,
			a.Topic,
			a.Title,
			a.Author,
			a.PublishedAt.UTC(),
			a.Description,
			a.URL,
		)

		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("failed to save article: %w", err)
		}
	}

	return firstErr
}
