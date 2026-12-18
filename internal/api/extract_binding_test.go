package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v5"
	"job-agent-api/internal/scraper"
)

type extractTestValidator struct{ v *validator.Validate }

func (v extractTestValidator) Validate(value any) error { return v.v.Struct(value) }

type extractTestExtractor struct {
	calls int
	url   string
}

func (e *extractTestExtractor) ScrapeContext(_ context.Context, url string) scraper.Result {
	e.calls++
	e.url = url
	return scraper.Result{Status: "ok"}
}

func invokeExtract(t *testing.T, body string, extractor *extractTestExtractor) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	e.Validator = extractTestValidator{validator.New()}
	req := httptest.NewRequest(http.MethodPost, "/extract", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	if err := NewExtractHandler(extractor).Handle(e.NewContext(req, rec)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	return rec
}

func TestExtractBindsValidJSONAndCallsExtractor(t *testing.T) {
	extractor := &extractTestExtractor{}
	rec := invokeExtract(t, `{"url":"https://example.com/job"}`, extractor)
	if rec.Code != http.StatusOK || extractor.calls != 1 || extractor.url != "https://example.com/job" {
		t.Fatalf("status=%d calls=%d url=%q", rec.Code, extractor.calls, extractor.url)
	}
}

func TestExtractRejectsInvalidRequestsWithoutCallingExtractor(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"malformed json", `{"url":`, http.StatusBadRequest},
		{"missing url", `{}`, http.StatusBadRequest},
		{"credentials", `{"url":"https://user:pass@example.com/job"}`, http.StatusBadRequest},
		{"unsupported scheme", `{"url":"file:///etc/passwd"}`, http.StatusBadRequest},
		{"oversized body", fmt.Sprintf(`{"url":"https://example.com/%s"}`, strings.Repeat("a", 8<<10)), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extractor := &extractTestExtractor{}
			rec := invokeExtract(t, tc.body, extractor)
			if rec.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.status, rec.Body)
			}
			if extractor.calls != 0 {
				t.Fatalf("extractor called %d times", extractor.calls)
			}
		})
	}
}
