package test

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"news-fetcher/internal/db"
	"news-fetcher/internal/service"
)

// setupTestDB creates an isolated SQLite database file inside an OS temporary directory
func setupTestDB(t *testing.T) (string, func()) {
	tmpDir, err := os.MkdirTemp("", "news-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test_news.db")
	database, err := db.InitDB(dbPath)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to init test db: %v", err)
	}

	cleanup := func() {
		database.Close()
		os.RemoveAll(tmpDir)
	}

	return dbPath, cleanup
}

// ---------------------------------------------------------------------
// TEST 1: Deduplication (URL Unique Constraint)
// ---------------------------------------------------------------------
func TestArticleDeduplication(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer database.Close()

	topic := "space"
	title := "James Webb Discovers New Galaxy"
	author := "Dr. Jane Doe"
	pubDate := time.Now().Add(-24 * time.Hour)
	description := "A new galaxy detected at high redshift."
	url := "https://example.com/jwst-galaxy"

	// Insert the article the first time
	err = db.SaveArticle(database, topic, title, author, pubDate, description, url)
	if err != nil {
		t.Fatalf("first insert failed: %v", err)
	}

	// Insert duplicate article with the exact same unique URL
	err = db.SaveArticle(database, topic, "Different Title But Same URL", author, pubDate, description, url)
	if err != nil {
		t.Fatalf("second insert with same URL threw an error: %v", err)
	}

	// Verify only 1 record exists in SQLite
	articles, err := db.GetArticlesByTopicAndDate(database, topic, 7, 10)
	if err != nil {
		t.Fatalf("failed to query articles: %v", err)
	}

	if len(articles) != 1 {
		t.Fatalf("expected exactly 1 article after duplicate insert, got %d", len(articles))
	}
	if articles[0].Title != title {
		t.Errorf("expected original title '%s', got '%s'", title, articles[0].Title)
	}
}

// ---------------------------------------------------------------------
// TEST 2: Concurrent Multi-User Access (Simulated Load)
// ---------------------------------------------------------------------
func TestConcurrentMultiUserAccess(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer database.Close()

	// Seed coverage and initial cached articles
	topic := "concurrency"
	_ = db.UpdateSearchCoverage(database, topic, 14, 20)
	baseTime := time.Now().Add(-2 * time.Hour)

	for i := 0; i < 20; i++ {
		url := fmt.Sprintf("https://example.com/article-%d", i)
		_ = db.SaveArticle(database, topic, fmt.Sprintf("Title %d", i), "Author", baseTime, "Desc", url)
	}

	// Simulate 15 concurrent users querying the database simultaneously
	var wg sync.WaitGroup
	numUsers := 15
	errorChan := make(chan error, numUsers)

	for u := 0; u < numUsers; u++ {
		wg.Add(1)
		go func(userId int) {
			defer wg.Done()
			job := service.RequestJob{
				Topic:  topic,
				Days:   7,
				Max:    5,
				APIKey: "not-needed-for-cache",
			}

			articles, err := service.ProcessRequestConcurrent(database, job)
			if err != nil {
				errorChan <- fmt.Errorf("user %d encountered error: %w", userId, err)
				return
			}
			if len(articles) == 0 {
				errorChan <- fmt.Errorf("user %d received 0 articles", userId)
				return
			}
			for _, a := range articles {
				if a.Source != "CACHE" {
					errorChan <- fmt.Errorf("user %d got article source '%s', expected CACHE", userId, a.Source)
					return
				}
			}
		}(u)
	}

	wg.Wait()
	close(errorChan)

	for err := range errorChan {
		t.Errorf("concurrency failure: %v", err)
	}
}

// ---------------------------------------------------------------------
// TEST 3: Live Incremental Caching & API vs Cache Logic
// ---------------------------------------------------------------------
func TestIncrementalCacheAndAPILogic(t *testing.T) {
	apiKey := os.Getenv("NEWSAPI_KEY")
	if apiKey == "" {
		t.Skip("NEWSAPI_KEY environment variable is not set; skipping live API test")
	}

	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer database.Close()

	topic := "nasa"

	// 1. Initial State: Zero days covered
	cov, err := db.GetSearchCoverage(database, topic)
	if err != nil || cov.DaysCovered != 0 {
		t.Fatalf("expected 0 coverage initially, got %d (err: %v)", cov.DaysCovered, err)
	}

	// 2. Query 1 (3 Days): Cache Miss -> calls live API
	articlesQ1, err := service.ProcessRequestConcurrent(database, service.RequestJob{
		Topic:  topic,
		Days:   3,
		Max:    2,
		APIKey: apiKey,
	})
	if err != nil {
		t.Fatalf("query 1 failed: %v", err)
	}
	if len(articlesQ1) == 0 {
		t.Fatalf("query 1 expected articles from API, got 0")
	}
	for _, a := range articlesQ1 {
		if a.Source != "API" {
			t.Errorf("query 1 expected Article.Source='API', got '%s'", a.Source)
		}
	}

	covQ1, _ := db.GetSearchCoverage(database, topic)
	if covQ1.DaysCovered != 3 || covQ1.LimitCovered != 2 {
		t.Fatalf("expected 3 days and limit 2, got %d days, limit %d", covQ1.DaysCovered, covQ1.LimitCovered)
	}

	// 3. Query 2 (Same topic, 3 Days): 100% CACHE HIT -> zero API calls
	articlesQ2, err := service.ProcessRequestConcurrent(database, service.RequestJob{
		Topic:  topic,
		Days:   3,
		Max:    2,
		APIKey: "",
	})
	if err != nil {
		t.Fatalf("query 2 failed: %v", err)
	}
	if len(articlesQ2) == 0 {
		t.Fatalf("query 2 expected cached articles, got 0")
	}
	for _, a := range articlesQ2 {
		if a.Source != "CACHE" {
			t.Errorf("query 2 expected Article.Source='CACHE', got '%s'", a.Source)
		}
	}

	// 4. Query 3 (Expanded to 7 Days): Partial Cache Hit
	articlesQ3, err := service.ProcessRequestConcurrent(database, service.RequestJob{
		Topic:  topic,
		Days:   7,
		Max:    4,
		APIKey: apiKey,
	})
	if err != nil {
		t.Fatalf("query 3 failed: %v", err)
	}

	coverageAfterQ3, _ := db.GetSearchCoverage(database, topic)
	if coverageAfterQ3.DaysCovered != 7 {
		t.Fatalf("expected coverage to expand to 7 days, got %d", coverageAfterQ3.DaysCovered)
	}
	if len(articlesQ3) < len(articlesQ1) {
		t.Errorf("expected merged articles count to be >= query 1 count")
	}
}

// ---------------------------------------------------------------------
// TEST 4: High-Concurrency Read/Write Contention & Mutex/Locking
// ---------------------------------------------------------------------
func TestConcurrentReadWriteLocking(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer database.Close()

	topic := "racing"
	var wg sync.WaitGroup
	numWriters := 10
	numReaders := 10
	errorChan := make(chan error, numWriters+numReaders)

	// Launch concurrent writers inserting articles & updating coverage
	for w := 0; w < numWriters; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				url := fmt.Sprintf("https://example.com/art-%d-%d", workerID, i)
				err := db.SaveArticle(database, topic, "Title", "Author", time.Now(), "Desc", url)
				if err != nil {
					errorChan <- fmt.Errorf("writer %d failed: %w", workerID, err)
					return
				}
				_ = db.UpdateSearchCoverage(database, topic, i+1, 10)
			}
		}(w)
	}

	// Simultaneously launch concurrent readers
	for r := 0; r < numReaders; r++ {
		wg.Add(1)
		go func(readerID int) {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				_, err := db.GetArticlesByTopicAndDate(database, topic, 7, 10)
				if err != nil {
					errorChan <- fmt.Errorf("reader %d failed: %w", readerID, err)
					return
				}
			}
		}(r)
	}

	wg.Wait()
	close(errorChan)

	for err := range errorChan {
		t.Errorf("locking collision detected: %v", err)
	}
}

// ---------------------------------------------------------------------
// TEST 5: Pipeline & Fan-Out / Fan-In Worker Pool Verification
// ---------------------------------------------------------------------
func TestIngestPipelineConcurrency(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}
	defer database.Close()

	topic := "pipeline-test"
	totalArticles := 30

	// Pre-seed articles directly into the database
	for i := 0; i < totalArticles; i++ {
		url := fmt.Sprintf("https://example.com/item-%d", i)
		err := db.SaveArticle(
			database,
			topic,
			fmt.Sprintf("Title %d", i),
			"Author",
			time.Now().Add(-time.Duration(i)*time.Hour),
			fmt.Sprintf("Portion snippet %d", i),
			url,
		)
		if err != nil {
			t.Fatalf("failed to insert test article %d: %v", i, err)
		}
	}
	_ = db.UpdateSearchCoverage(database, topic, 30, totalArticles)

	// Run concurrent callers that hit the database and channel pipelines simultaneously
	var wg sync.WaitGroup
	concurrentCallers := 10
	errChan := make(chan error, concurrentCallers)

	for c := 0; c < concurrentCallers; c++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			job := service.RequestJob{
				Topic:  topic,
				Days:   30,
				Max:    totalArticles,
				APIKey: "",
			}

			articles, err := service.ProcessRequestConcurrent(database, job)
			if err != nil {
				errChan <- fmt.Errorf("caller %d failed: %w", id, err)
				return
			}
			if len(articles) != totalArticles {
				errChan <- fmt.Errorf("caller %d expected %d articles, got %d", id, totalArticles, len(articles))
				return
			}
		}(c)
	}

	wg.Wait()
	close(errChan)

	for err := range errChan {
		t.Errorf("pipeline concurrency test failed: %v", err)
	}
}
