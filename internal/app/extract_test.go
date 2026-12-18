package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"job-agent-api/internal/scraper"
)

type extractStub struct {
	got    string
	result scraper.Result
}

func (s *extractStub) ScrapeContext(_ context.Context, rawURL string) scraper.Result {
	s.got = rawURL
	return s.result
}

func TestExtractRouteReturnsScrapedResultWithoutAuthentication(t *testing.T) {
	stub := &extractStub{result: scraper.Result{Status: "success", Quality: scraper.QualityAssessment{Sufficient: true}, Job: scraper.Job{Title: "Backend Engineer", Description: "Build reliable APIs."}}}
	e := New(Dependencies{Extractor: stub})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/jobs/1"}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	e.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body)
	}
	if stub.got != "https://example.com/jobs/1" {
		t.Fatalf("URL = %q", stub.got)
	}
	var got struct {
		AIContext *scraper.JobAIContext `json:"ai_context"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.AIContext == nil || got.AIContext.Title != "Backend Engineer" {
		t.Fatalf("response = %+v", got)
	}
	if strings.Contains(resp.Body.String(), `"status"`) || strings.Contains(resp.Body.String(), `"quality"`) {
		t.Fatalf("response leaked extraction metadata: %s", resp.Body)
	}
}

func TestExtractRouteLogsPreviousResponseForInvestigation(t *testing.T) {
	for _, status := range []string{"success", "partial", "error"} {
		t.Run(status, func(t *testing.T) {
			result := scraper.Result{
				Status: status, Quality: scraper.QualityAssessment{Sufficient: true},
				Job:   scraper.Job{Title: "Backend Engineer", Description: "Build reliable APIs."},
				Error: "private provider detail", FallbackError: "private provider detail",
				Attempts: []scraper.Attempt{{Fetcher: "http", Error: "private provider detail"}},
			}
			e := New(Dependencies{Extractor: &extractStub{result: result}})
			var logs bytes.Buffer
			e.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
			postExtract(e, `{"url":"https://example.com/jobs/1"}`)
			result.Error = "Não foi possível concluir a extração."
			result.FallbackError = "Uma estratégia alternativa falhou."
			result.Attempts[0].Error = "A tentativa não foi concluída com sucesso."
			wantJSON, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]any
			if err := json.Unmarshal(wantJSON, &want); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
				var entry map[string]any
				if err := json.Unmarshal(line, &entry); err != nil {
					t.Fatal(err)
				}
				if response, ok := entry["resultado"]; ok {
					found = true
					if !reflect.DeepEqual(response, want) {
						t.Fatalf("logged result = %#v, want %#v", response, want)
					}
				}
			}
			if !found {
				t.Fatalf("previous response missing from logs: %s", &logs)
			}
			if strings.Contains(logs.String(), "private provider detail") {
				t.Fatal("raw provider error leaked in logs")
			}
		})
	}
}

func TestExtractRouteRejectsMissingURL(t *testing.T) {
	e := New(Dependencies{Extractor: &extractStub{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	e.ServeHTTP(resp, req)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body)
	}
}
