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

	// 3. Build concise article context for LLM synthesis
	var sb strings.Builder
	for i, a := range articles {
		fmt.Fprintf(&sb, "[%d] Title: %s | Published: %s | Description: %s\n",
			i+1, a.Title, a.PublishedAt.Format("2006-01-02"), a.Description)
	}

	answer, err := llmClient.SynthesizeAnswer(job.Prompt, sb.String())
	if err != nil {
		return NaturalLanguageResponse{
			Parsed:   parsed,
			Articles: articles,
		}, fmt.Errorf("LLM synthesis error: %w", err)
	}

	return NaturalLanguageResponse{
		Parsed:   parsed,
		Articles: articles,
		Answer:   answer,
	}, nil
}

// ProcessRequestConcurrent coordinates caching, network retrieval, and concurrent ingestion
func ProcessRequestConcurrent(database *sql.DB, job RequestJob) ([]db.CachedArticle, error) {
	cov, err := db.GetSearchCoverage(database, job.Topic)
	if err != nil {
		return nil, fmt.Errorf("read search history error: %w", err)
	}

	// 1. Retrieve cached items up to job.Max
	cached, err := db.GetArticlesByTopicAndDate(database, job.Topic, job.Days, job.Max)
	if err != nil {
		return nil, err
	}

	// 2. Full Cache Hit Check
	if cov.DaysCovered >= job.Days && (cov.LimitCovered >= job.Max || len(cached) >= job.Max) && cov.DaysCovered > 0 {
		if len(cached) > job.Max {
			cached = cached[:job.Max]
		}
		for i := range cached {
			cached[i].Source = "CACHE"
		}
		return cached, nil
	}

	// 3. Partial Cache Hit Check
	needed := job.Max - len(cached)
	if needed <= 0 {
		for i := range cached {
			cached[i].Source = "CACHE"
		}
		return cached[:job.Max], nil
	}

	cachedURLMap := make(map[string]bool)
	for _, item := range cached {
		cachedURLMap[item.URL] = true
	}

	now := time.Now()
	fromDate := now.AddDate(0, 0, -job.Days).Format("2006-01-02")
	var toDate string

	if cov.DaysCovered > 0 && job.Days > cov.DaysCovered {
		toDate = now.AddDate(0, 0, -cov.DaysCovered).Format("2006-01-02")
	}

	// 4. Fetch ONLY the missing count ('needed') from the API
	freshArticles, err := api.FetchNewsWindow(job.APIKey, job.Topic, fromDate, toDate, needed)
	if err != nil {
		return nil, fmt.Errorf("api error: %w", err)
	}

	// 5. Ingest fresh articles concurrently via worker pool
	if len(freshArticles) > 0 {
		if err := ingestArticlesConcurrently(database, job.Topic, freshArticles); err != nil {
			return nil, err
		}
	}

	newDays := job.Days
	if cov.DaysCovered > newDays {
		newDays = cov.DaysCovered
	}
	newMax := job.Max
	if cov.LimitCovered > newMax {
		newMax = cov.LimitCovered
	}
	_ = db.UpdateSearchCoverage(database, job.Topic, newDays, newMax)

	// 6. Retrieve merged results from database up to requested job.Max
	allArticles, err := db.GetArticlesByTopicAndDate(database, job.Topic, job.Days, job.Max)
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
					parsedTime = time.Now()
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

	for res := range resultsChan {
		if res.Err != nil {
			continue
		}
		a := res.Article
		_ = db.SaveArticle(database, a.Topic, a.Title, a.Author, a.PublishedAt, a.Description, a.URL)
	}

	return nil
}
