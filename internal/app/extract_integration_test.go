package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"job-agent-api/internal/scraper"
)

func postExtract(e http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	e.ServeHTTP(resp, req)
	return resp
}

func TestExtractRouteRejectsInvalidOrOversizedInput(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"url":"not-a-url"}`, http.StatusBadRequest},
		{`{"url":"https://example.com/jobs/1"}{}`, http.StatusBadRequest},
		{`{"url":"https://example.com/` + strings.Repeat("a", 8192) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		stub := &extractStub{}
		resp := postExtract(New(Dependencies{Extractor: stub}), tc.body)
		if resp.Code != tc.want || stub.got != "" {
			t.Errorf("status = %d, want %d; extractor called = %t", resp.Code, tc.want, stub.got != "")
		}
	}
}

func TestExtractRouteDoesNotExposeRawProviderErrors(t *testing.T) {
	stub := &extractStub{result: scraper.Result{
		Status: "partial", Job: scraper.Job{Title: "Backend Engineer"},
		Error: "private provider detail", FallbackError: "private provider detail",
		Attempts: []scraper.Attempt{{Fetcher: "jina_html", Error: "private provider detail"}},
	}}
	resp := postExtract(New(Dependencies{Extractor: stub}), `{"url":"https://example.com/jobs/1"}`)
	var got scraper.Result
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || got.Status != "partial" || got.Job.Title != "Backend Engineer" || len(got.Attempts) != 1 ||
		strings.Contains(resp.Body.String(), "private provider detail") {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body)
	}
}

func TestExtractRouteLimitsRequestRate(t *testing.T) {
	validResult := scraper.Result{Status: "success", Quality: scraper.QualityAssessment{Sufficient: true}, Job: scraper.Job{Title: "Engineer", Description: "Build reliable software."}}
	e := New(Dependencies{Extractor: &extractStub{result: validResult}})
	for i := 0; i < 13; i++ {
		resp := postExtract(e, `{"url":"https://example.com/jobs/1"}`)
		want := http.StatusOK
		if i == 12 {
			want = http.StatusTooManyRequests
		}
		if resp.Code != want {
			t.Fatalf("request %d: status = %d, want %d", i+1, resp.Code, want)
		}
	}
}

type extractFunc func(context.Context, string) scraper.Result

func (f extractFunc) ScrapeContext(ctx context.Context, rawURL string) scraper.Result {
	return f(ctx, rawURL)
}

func TestExtractRouteLimitsConcurrentAcquisitions(t *testing.T) {
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	defer close(release)
	e := New(Dependencies{Extractor: extractFunc(func(context.Context, string) scraper.Result {
		started <- struct{}{}
		<-release
		return scraper.Result{Status: "success", Quality: scraper.QualityAssessment{Sufficient: true}, Job: scraper.Job{Title: "Engineer", Description: "Build reliable software."}}
	})})
	const body = `{"url":"https://example.com/jobs/1"}`
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for i := 0; i < 3; i++ {
		go postExtract(e, body)
		select {
		case <-started:
		case <-timer.C:
			t.Fatal("an admitted extraction did not start")
		}
	}
	result := make(chan int, 1)
	go func() { result <- postExtract(e, body).Code }()
	select {
	case status := <-result:
		if status != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want 429", status)
		}
	case <-timer.C:
		t.Fatal("extraction above the concurrency limit was not rejected immediately")
	}
}

func TestExtractRouteRunsRealEngineWithoutFallbackForSufficientHTML(t *testing.T) {
	fixture, err := os.ReadFile("../scraper/testdata/jsonld.html")
	if err != nil {
		t.Fatal(err)
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "job=123" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(fixture)
	}))
	defer target.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("Jina must not be called after a sufficient direct result")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer provider.Close()
	engine := scraper.NewWithJina(scraper.FetchConfig{AllowPrivateAddresses: true}, scraper.JinaConfig{
		BaseURL: provider.URL, AllowPrivateTargets: true,
	})
	e := New(Dependencies{Extractor: engine})
	resp := postExtract(e, `{"url":"`+target.URL+`/jobs/123?job=123"}`)
	var got struct {
		AIContext *scraper.JobAIContext `json:"ai_context"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || got.AIContext == nil || got.AIContext.Title == "" || got.AIContext.Description == "" {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body)
	}
}

func TestExtractRouteRunsConfiguredJinaFallbackForCSR(t *testing.T) {
	fixture := func(name string) []byte {
		t.Helper()
		body, err := os.ReadFile("../scraper/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	html := fixture("inhire-csr.html")
	markdown := fixture("inhire-jina.mock.md")
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(html)
	}))
	defer target.Close()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Respond-With"); got != "markdown" {
			t.Errorf("format = %q, want markdown", got)
		}
		_, _ = w.Write(markdown)
	}))
	defer provider.Close()
	t.Setenv("JINA_API_KEY", "")
	engine := scraper.NewWithJina(scraper.FetchConfig{AllowPrivateAddresses: true}, scraper.JinaConfig{
		BaseURL: provider.URL, AllowPrivateTargets: true,
	})
	resp := postExtract(New(Dependencies{Extractor: engine}), `{"url":"`+target.URL+`/jobs/98765"}`)
	var got struct {
		AIContext *scraper.JobAIContext `json:"ai_context"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || got.AIContext == nil || got.AIContext.Title == "" || len(got.AIContext.Requirements) != 2 {
		t.Fatalf("status = %d, body = %s", resp.Code, resp.Body)
	}
}
