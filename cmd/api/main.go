package main

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"job-agent-api/internal/app"
	"job-agent-api/internal/cron"
	"job-agent-api/internal/database"
	"job-agent-api/internal/repository"
	"job-agent-api/internal/scraper"
	"job-agent-api/internal/service"
)

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	scheduler, err := cron.New(os.Getenv("SCRAPPER_URL"), http.DefaultClient)
	if err != nil {
		panic(err)
	}

	defer scheduler.Shutdown()
	scheduler.Start()

	host := getEnv("DB_HOST", "localhost")
	portStr := getEnv("DB_PORT", "5432")
	user := getEnv("DB_USER", "jacob")
	password := getEnv("DB_PASSWORD", "password")
	dbname := getEnv("DB_NAME", "bookstoreDB")
	sslmode := getEnv("DB_SSLMODE", "disable")

	port, err := strconv.Atoi(portStr)
	if err != nil {
		port = 5432
	}

	connString := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=%s",
		user, password, host, port, dbname, sslmode)

	DB := database.NewDatabase(connString)
	defer DB.Pool.Close()

	roles := service.NewRoleService(repository.NewRoleRepository(DB.Query))
	jobList := service.NewJobListService(repository.NewJobListRepository(DB.Query))
	extractor := newJobExtractor()
	e := app.New(app.Dependencies{
		Database: DB, Roles: roles, JobList: jobList, Extractor: extractor,
	})

	if err := e.Start(":1323"); err != nil {
		e.Logger.Error("failed to start server", "error", err)
	}
}

func newJobExtractor() *scraper.Scraper {
	fetchConfig := scraper.FetchConfig{UserAgent: "go-job-agent-api/1.0 (HTTP job extraction)"}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("JINA_ENABLED")), "true") {
		return scraper.New(fetchConfig)
	}
	return scraper.NewWithJina(fetchConfig, scraper.JinaConfig{
		BaseURL: strings.TrimSpace(os.Getenv("JINA_BASE_URL")),
		APIKey:  os.Getenv("JINA_API_KEY"),
		Format:  strings.ToLower(strings.TrimSpace(os.Getenv("JINA_FORMAT"))),
		NoCache: strings.EqualFold(strings.TrimSpace(os.Getenv("JINA_NO_CACHE")), "true"),
	})
}
