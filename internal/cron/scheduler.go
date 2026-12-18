package cron

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/go-co-op/gocron/v2"
)

// New creates the scheduler and registers the existing scraper job without starting it.
func New(scrapperURL string, client *http.Client) (gocron.Scheduler, error) {
	scheduler, err := gocron.NewScheduler()
	if err != nil {
		return nil, fmt.Errorf("criar scheduler: %w", err)
	}
	_, err = scheduler.NewJob(gocron.DurationJob(2*time.Hour), gocron.NewTask(func() {
		log.Println("Ativando Scrapper")
		if scrapperURL == "" {
			log.Println("SCRAPPER_URL não definido")
			return
		}
		resp, err := client.Get(scrapperURL)
		if err != nil {
			log.Println("Erro:", err)
			return
		}
		defer resp.Body.Close()
		log.Println("Ping enviado:", resp.StatusCode)
	}))
	if err != nil {
		_ = scheduler.Shutdown()
		return nil, fmt.Errorf("registrar tarefa do scraper: %w", err)
	}
	return scheduler, nil
}
