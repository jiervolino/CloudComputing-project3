package test

import (
	"os"
	"testing"
	"time"

	"news-fetcher/internal/db"
	"news-fetcher/internal/service"
)

func TestCrossTopicDeduplication(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	for _, topic := range []string{"technology", "artificial intelligence"} {
		err := db.SaveArticle(
			database,
			topic,
			"AI Technology News",
			"Author",
			time.Now().UTC(),
			"Description",
			"https://example.com/ai-news",
		)
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, topic := range []string{"technology", "artificial intelligence"} {
		articles, err := db.GetArticlesByTopicAndDate(
			database, topic, 7, 10,
		)
		if err != nil {
			t.Fatal(err)
		}
		if len(articles) != 1 {
			t.Fatalf("expected one article for %s, got %d",
				topic, len(articles))
		}
	}
}

func TestSearchCoverageReplacement(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	if err := db.UpdateSearchCoverage(database, "technology", 14, 10); err != nil {
		t.Fatal(err)
	}

	if err := db.UpdateSearchCoverage(database, "technology", 3, 2); err != nil {
		t.Fatal(err)
	}

	coverage, err := db.GetSearchCoverage(database, "technology")
	if err != nil {
		t.Fatal(err)
	}

	if coverage.DaysCovered != 3 || coverage.LimitCovered != 2 {
		t.Fatalf("unexpected search coverage: %+v", coverage)
	}

	if coverage.LastQueriedAt.IsZero() {
		t.Fatal("missing search timestamp")
	}
}

func TestFreshCacheWithoutAPIKey(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	topic := "technology"

	err = db.SaveArticle(
		database,
		topic,
		"Technology News",
		"Author",
		time.Now().UTC(),
		"Description",
		"https://example.com/technology",
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.UpdateSearchCoverage(database, topic, 7, 1); err != nil {
		t.Fatal(err)
	}

	articles, err := service.ProcessRequestConcurrent(
		database,
		service.RequestJob{
			Topic:  topic,
			Days:   7,
			Max:    1,
			APIKey: "",
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(articles) != 1 {
		t.Fatalf("expected one cached article, got %d", len(articles))
	}

	if articles[0].Source != "CACHE" {
		t.Fatal("expected article to come from cache")
	}
}

func TestExpiredCacheRefresh(t *testing.T) {
	apiKey := os.Getenv("NEWSAPI_KEY")
	if apiKey == "" {
		t.Skip("NEWSAPI_KEY not set; skipping live refresh test")
	}

	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	database, err := db.InitDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	topic := "nasa"

	if err := db.UpdateSearchCoverage(database, topic, 7, 3); err != nil {
		t.Fatal(err)
	}

	expiredTime := time.Now().UTC().Add(-2 * time.Hour)

	_, err = database.Exec(
		"UPDATE searches SET last_queried_at = ? WHERE topic = ?",
		expiredTime, topic,
	)
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.ProcessRequestConcurrent(
		database,
		service.RequestJob{
			Topic:  topic,
			Days:   7,
			Max:    3,
			APIKey: apiKey,
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	coverage, err := db.GetSearchCoverage(database, topic)
	if err != nil {
		t.Fatal(err)
	}

	if time.Since(coverage.LastQueriedAt) >= time.Hour {
		t.Fatal("expired cache was not refreshed")
	}
}
