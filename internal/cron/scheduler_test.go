package cron

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSchedulerRegistersAndRunsScraperPing(t *testing.T) {
	requests := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	scheduler, err := New(srv.URL+"/scrape", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer scheduler.Shutdown()
	jobs := scheduler.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("registered jobs = %d, want 1", len(jobs))
	}
	scheduler.Start()
	if err := jobs[0].RunNow(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-requests:
		if got != "GET /scrape" {
			t.Fatalf("scraper request = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not dispatch scraper ping")
	}
}
