package db

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// CachedArticle defines the Go representation of a news article record stored in the database.
type CachedArticle struct {
	ID          int64
	Topic       string
	Title       string
	Author      string
	PublishedAt time.Time
	Description string
	URL         string
	Source      string // "CACHE" or "API"
}

// SearchCoverage tracks the depth of previous searches for a given topic.
type SearchCoverage struct {
	DaysCovered   int
	LimitCovered  int
	LastQueriedAt time.Time
}

// InitDB initializes tables for articles and search history tracking
func InitDB(dbPath string) (*sql.DB, error) {
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", dbPath)
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open sqlite database: %w", err)
	}

	// SQLite WAL mode permits concurrent readers alongside a writer
	database.SetMaxOpenConns(10)
	database.SetMaxIdleConns(5)
	database.SetConnMaxLifetime(time.Hour)

	createTableQuery := `
		CREATE TABLE IF NOT EXISTS articles (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		topic TEXT NOT NULL,
		title TEXT NOT NULL,
		author TEXT,
		published_at DATETIME NOT NULL,
		description TEXT,
		url TEXT NOT NULL,
		UNIQUE(topic, url)
	);
	CREATE INDEX IF NOT EXISTS idx_topic_date ON articles(topic, published_at);

	CREATE TABLE IF NOT EXISTS searches (
		topic TEXT PRIMARY KEY,
		max_days_covered INTEGER NOT NULL,
		max_limit_covered INTEGER NOT NULL DEFAULT 0,
		last_queried_at DATETIME NOT NULL
	);
	`

	if _, err := database.Exec(createTableQuery); err != nil {
		database.Close()
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	return database, nil
}

// GetSearchCoverage retrieves previous search coverage
// and the time of the most recent successful API retrieval.
func GetSearchCoverage(db *sql.DB, topic string) (SearchCoverage, error) {
	query := `
        SELECT max_days_covered,
               max_limit_covered,
               last_queried_at
        FROM searches
        WHERE topic = ?;
    `

	var cov SearchCoverage

	err := db.QueryRow(query, topic).Scan(
		&cov.DaysCovered,
		&cov.LimitCovered,
		&cov.LastQueriedAt,
	)

	if err == sql.ErrNoRows {
		return SearchCoverage{}, nil
	}

	if err != nil {
		return SearchCoverage{}, fmt.Errorf(
			"failed to get search coverage: %w", err,
		)
	}

	return cov, nil
}

// UpdateSearchCoverage records the expanded days and article limit for a topic
func UpdateSearchCoverage(db *sql.DB, topic string, days int, maxLimit int) error {
	query := `
        INSERT INTO searches (
            topic,
            max_days_covered,
            max_limit_covered,
            last_queried_at
        )
        VALUES (?, ?, ?, ?)
        ON CONFLICT(topic) DO UPDATE SET
            max_days_covered = excluded.max_days_covered,
            max_limit_covered = excluded.max_limit_covered,
            last_queried_at = excluded.last_queried_at;
    `

	_, err := db.Exec(
		query, topic, days, maxLimit, time.Now().UTC(),
	)

	return err
}

// GetArticlesByTopicAndDate retrieves cached articles for a topic within N days
func GetArticlesByTopicAndDate(db *sql.DB, topic string, days int, maxLimit int) ([]CachedArticle, error) {
	now := time.Now().UTC()
	today := time.Date(
		now.Year(), now.Month(), now.Day(),
		0, 0, 0, 0, time.UTC,
	)
	fromDate := today.AddDate(0, 0, -(days - 1))
	query := `
	SELECT id, topic, title, COALESCE(author, 'Unknown'), published_at, COALESCE(description, ''), url
	FROM articles
	WHERE topic = ? AND published_at >= ?
	ORDER BY published_at DESC
	LIMIT ?;`

	rows, err := db.Query(query, topic, fromDate, maxLimit)
	if err != nil {
		return nil, fmt.Errorf("database query failed: %w", err)
	}
	defer rows.Close()

	var results []CachedArticle
	for rows.Next() {
		var a CachedArticle
		if err := rows.Scan(&a.ID, &a.Topic, &a.Title, &a.Author, &a.PublishedAt, &a.Description, &a.URL); err != nil {
			return nil, fmt.Errorf("row scan failed: %w", err)
		}
		results = append(results, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("article iteration failed: %w", err)
	}
	return results, nil
}

// SaveArticle inserts an article into SQLite;
// ignores duplicate URLs within the same topic.
func SaveArticle(db *sql.DB, topic, title, author string, publishedAt time.Time, description, articleURL string) error {
	query := `
		INSERT OR IGNORE INTO articles (topic, title, author, published_at, description, url)
		VALUES (?, ?, ?, ?, ?, ?);
	`

	_, err := db.Exec(query, topic, title, author, publishedAt.UTC(), description, articleURL)
	return err
}
