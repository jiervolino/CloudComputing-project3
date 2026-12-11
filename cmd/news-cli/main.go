package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"news-fetcher/internal/db"
	"news-fetcher/internal/llm"
	"news-fetcher/internal/service"
)

type MultiNLResult struct {
	UserIndex int
	Prompt    string
	Response  service.NaturalLanguageResponse
	Err       error
	Duration  time.Duration
}

func main() {
	apiKey := os.Getenv("NEWSAPI_KEY")

	database, err := db.InitDB("news.db")
	if err != nil {
		log.Fatalf("Database initialization error: %v", err)
	}
	defer database.Close()

	llmClient := llm.NewClient()
	reader := bufio.NewReader(os.Stdin)

	fmt.Println("=============================================================")
	fmt.Println("   Welcome to Jenna and Sydney's AI Natural-Language News    ")
	fmt.Printf("   Model: %s @ %s\n", llmClient.Model, llmClient.BaseURL)
	fmt.Println("=============================================================")

	for {
		fmt.Println("\nNew Search Session (or type 'exit' to quit)")

		countStr := promptInput(reader, "How many concurrent natural-language queries would you like to run?")
		if strings.ToLower(countStr) == "exit" {
			fmt.Println("Exiting News CLI. Goodbye!")
			return
		}

		reqCount, err := strconv.Atoi(countStr)
		if err != nil || reqCount <= 0 {
			fmt.Println("Invalid count. Please enter a positive integer (e.g. 1, 2, 3).")
			continue
		}

		jobs := make([]service.NaturalLanguageJob, 0, reqCount)
		for i := 1; i <= reqCount; i++ {
			var prompt string
			for {
				prompt = promptInput(reader, fmt.Sprintf("[User #%d] Enter your news question", i))
				if strings.ToLower(prompt) == "exit" {
					fmt.Println("Exiting News CLI. Goodbye!")
					return
				}
				if prompt != "" {
					break
				}
				fmt.Println("Question cannot be empty.")
			}
			jobs = append(jobs, service.NaturalLanguageJob{
				Prompt: prompt,
				APIKey: apiKey,
			})
		}

		fmt.Printf("\n[CONCURRENT LLM EXECUTION] Processing %d natural-language queries via goroutines & channels...\n", len(jobs))
		startAll := time.Now()

		resultsChan := make(chan MultiNLResult, len(jobs))
		var wg sync.WaitGroup

		for idx, job := range jobs {
			wg.Add(1)
			go func(userNum int, j service.NaturalLanguageJob) {
				defer wg.Done()
				t0 := time.Now()

				resp, execErr := service.ProcessNaturalLanguageQuery(database, llmClient, j)
				resultsChan <- MultiNLResult{
					UserIndex: userNum,
					Prompt:    j.Prompt,
					Response:  resp,
					Err:       execErr,
					Duration:  time.Since(t0),
				}
			}(idx+1, job)
		}

		go func() {
			wg.Wait()
			close(resultsChan)
		}()

		for res := range resultsChan {
			fmt.Println("=============================================================")
			if res.Err != nil {
				fmt.Printf("[User #%d] Query '%s' failed in %v: %v\n", res.UserIndex, res.Prompt, res.Duration, res.Err)
				continue
			}
			fmt.Printf("[User #%d] Query: \"%s\"\n", res.UserIndex, res.Prompt)
			fmt.Printf("LLM Extracted -> Topic: '%s' | Days: %d | Max: %d | Intent: %s (Completed in %v)\n\n",
				res.Response.Parsed.Topic,
				res.Response.Parsed.Days,
				res.Response.Parsed.MaxArticles,
				res.Response.Parsed.Intent,
				res.Duration,
			)
			fmt.Println("--- LLM Answer ---")
			fmt.Println(res.Response.Answer)
			fmt.Println("\n--- Source Articles ---")
			printArticles(res.Response.Articles)
		}

		fmt.Println("=============================================================")
		fmt.Printf("All %d concurrent LLM requests completed in %v\n", len(jobs), time.Since(startAll))
		fmt.Println("=============================================================")
	}
}

func promptInput(reader *bufio.Reader, label string) string {
	fmt.Printf("%s: ", label)
	input, _ := reader.ReadString('\n')
	return strings.TrimSpace(input)
}

func printArticles(articles []db.CachedArticle) {
	if len(articles) == 0 {
		fmt.Println("No articles found matching your query.")
		return
	}

	for i, a := range articles {
		author := a.Author
		if author == "" {
			author = "Unknown"
		}
		badge := fmt.Sprintf("[%s HIT]", a.Source)
		fmt.Printf("[%d] %s %s\n", i+1, badge, a.Title)
		fmt.Printf("    Author:      %s\n", author)
		fmt.Printf("    Date:        %s\n", a.PublishedAt.Format("2006-01-02 15:04:05"))
		fmt.Printf("    URL:         %s\n\n", a.URL)
	}
}
