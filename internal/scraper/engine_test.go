package scraper

import (
	"context"
	"errors"
	"testing"
	"time"
)

type engineTestFetcher struct {
	name     string
	document Document
	err      error
	calls    int
}

func (f *engineTestFetcher) Name() string { return f.name }

func (f *engineTestFetcher) FetchDocument(ctx context.Context, target string) (Document, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	document := f.document
	document.OriginalURL = target
	return document, f.err
}

type engineTestExtractor struct{}

func (engineTestExtractor) Supports(document Document) bool {
	return document.Format == FormatText
}

func (engineTestExtractor) Extract(ctx context.Context, document Document) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return string(document.Raw), nil
}

type engineTestValidator struct{}

func (engineTestValidator) Validate(value string) QualityAssessment {
	return QualityAssessment{
		Score:      20,
		Sufficient: value == "complete",
	}
}

type engineTestNormalizer struct{}

func (engineTestNormalizer) Merge(current, next string) string {
	if current == "" || next == "complete" {
		return next
	}
	return current
}

func testEngine(fetchers ...DocumentFetcher) FallbackEngine[string] {
	return FallbackEngine[string]{
		Fetchers:   fetchers,
		Extractors: []Extractor[string]{engineTestExtractor{}},
		Validator:  engineTestValidator{},
		Normalizer: engineTestNormalizer{},
	}
}

func testTextFetcher(name, value string) *engineTestFetcher {
	return &engineTestFetcher{
		name: name,
		document: Document{
			Raw: []byte(value), Format: FormatText, StatusCode: 200,
		},
	}
}

func TestFallbackEngineTriesUntilSufficientAndStops(t *testing.T) {
	first := testTextFetcher("static", "partial")
	second := testTextFetcher("remote", "complete")
	third := testTextFetcher("unused", "complete")
	engine := testEngine(first, second, third)

	result, err := engine.Run(context.Background(), "https://example.test/page", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Data != "complete" || !result.Assessment.Sufficient {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(result.Attempts) != 2 || result.SelectedFetcher != "remote" || third.calls != 0 {
		t.Fatalf("fallback did not stop after success: attempts=%+v third calls=%d", result.Attempts, third.calls)
	}
	if result.Attempts[0].Status != "insufficient_content" || result.Attempts[1].Status != "success" {
		t.Fatalf("unexpected attempt diagnostics: %+v", result.Attempts)
	}
}

type resultEngineExtractor struct {
	results map[string]Result
}

func (e resultEngineExtractor) Supports(document Document) bool {
	return document.Format == FormatText
}

func (e resultEngineExtractor) Extract(_ context.Context, document Document) (Result, error) {
	return e.results[string(document.Raw)], nil
}

func TestFallbackEngineRejectsEmptyCompanyURLAndInstitutionalOnlyResults(t *testing.T) {
	targetURL := "https://example.test/jobs/42?id=42"
	valid := Result{
		Job: Job{
			Title:       "Platform Engineer",
			Company:     "Example Corp",
			Description: "We are looking for an engineer to design and maintain platform services.",
			SourceURL:   targetURL,
		},
		FieldSources: map[string]string{
			"title": "jina_markdown", "company": "jina_markdown",
			"description": "jina_markdown", "source_url": "input",
		},
		SemanticEvidence: true,
	}
	cases := map[string]Result{
		"empty struct": {},
		"company only": {
			Job:          Job{Company: "Example Corp"},
			FieldSources: map[string]string{"company": "metadata"},
		},
		"URL and identifier only": {
			Job:          Job{SourceURL: targetURL, ExternalID: "42"},
			FieldSources: map[string]string{"source_url": "input", "external_id": "url"},
		},
		"institutional metadata": {
			Job: Job{
				Title: "Example Careers", Company: "Example Corp",
				Description: "Explore career opportunities and learn about our mission.",
			},
			FieldSources: map[string]string{
				"title": "metadata", "company": "metadata", "description": "metadata",
			},
		},
	}
	for name, partial := range cases {
		t.Run(name, func(t *testing.T) {
			first := testTextFetcher("direct_http", name)
			second := testTextFetcher("jina_markdown", "valid")
			engine := FallbackEngine[Result]{
				Fetchers: []DocumentFetcher{first, second},
				Extractors: []Extractor[Result]{
					resultEngineExtractor{results: map[string]Result{name: partial, "valid": valid}},
				},
				Validator:  jobQualityValidator{},
				Normalizer: jobResultNormalizer{},
			}
			result, err := engine.Run(context.Background(), targetURL, initialResult(targetURL))
			if err != nil {
				t.Fatal(err)
			}
			if !result.Assessment.Sufficient || len(result.Attempts) != 2 ||
				result.SelectedFetcher != "jina_markdown" || second.calls != 1 {
				t.Fatalf("insufficient first result did not fall back: result=%+v calls=%d", result, second.calls)
			}
		})
	}
}

func TestFallbackEngineReturnsBestPartialAfterFailures(t *testing.T) {
	first := testTextFetcher("partial", "partial")
	second := &engineTestFetcher{name: "failed", err: errors.New("temporary outage")}
	engine := testEngine(first, second)

	result, err := engine.Run(context.Background(), "https://example.test/page", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Data != "partial" || result.Assessment.Sufficient || len(result.Attempts) != 2 {
		t.Fatalf("partial result or diagnostics lost: %+v", result)
	}
	if result.Attempts[1].Status != "fetch_failed" {
		t.Fatalf("failed fetch status = %q", result.Attempts[1].Status)
	}
}

func TestFallbackEngineHonorsAttemptLimitAndRateLimit(t *testing.T) {
	first := testTextFetcher("one", "partial")
	second := testTextFetcher("two", "partial")
	third := testTextFetcher("three", "complete")
	engine := testEngine(first, second, third)
	engine.Config = EngineConfig{MaxAttempts: 2, RateLimit: 15 * time.Millisecond}

	started := time.Now()
	result, err := engine.Run(context.Background(), "https://example.test/page", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Attempts) != 2 || third.calls != 0 {
		t.Fatalf("attempt limit was not enforced: attempts=%d third calls=%d", len(result.Attempts), third.calls)
	}
	if time.Since(started) < 12*time.Millisecond {
		t.Fatalf("configured rate limit was not observed: elapsed=%s", time.Since(started))
	}
}

type waitingFetcher struct{ name string }

func (f waitingFetcher) Name() string { return f.name }

func (f waitingFetcher) FetchDocument(ctx context.Context, _ string) (Document, error) {
	<-ctx.Done()
	return Document{}, ctx.Err()
}

func TestFallbackEngineHonorsGlobalTimeoutAndCancellation(t *testing.T) {
	engine := testEngine(waitingFetcher{name: "wait"})
	engine.Config = EngineConfig{GlobalTimeout: 20 * time.Millisecond, AttemptTimeout: time.Second}
	result, err := engine.Run(context.Background(), "https://example.test/page", "")
	if !errors.Is(err, context.DeadlineExceeded) || len(result.Attempts) != 1 {
		t.Fatalf("global timeout not reported: result=%+v err=%v", result, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := engine.Run(ctx, "https://example.test/page", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("context cancellation not surfaced: %v", err)
	}
}
