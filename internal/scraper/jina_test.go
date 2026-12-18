package scraper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestJinaFetcherHeadersAndUnescapedTargetURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/https://target.example/jobs/42?lang=en" ||
			r.URL.RawQuery != "" || strings.Contains(r.URL.EscapedPath(), "%2F") {
			t.Errorf("target path = %q query=%q", r.URL.Path, r.URL.RawQuery)
		}
		if r.Header.Get("X-Timeout") != "5" ||
			r.Header.Get("X-No-Cache") != "true" ||
			r.Header.Get("X-Respond-With") != "markdown" ||
			r.Header.Get("X-Wait-For-Selector") != "main" ||
			r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("unexpected Jina headers: %v", r.Header)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = fmt.Fprint(w, "# Software Engineer")
	}))
	defer server.Close()

	fetcher := NewJinaFetcher(JinaConfig{
		BaseURL: server.URL, Timeout: 5 * time.Second, APIKey: "test-key",
		NoCache: true, Format: "markdown", WaitForSelector: "main",
		AllowPrivateTargets: true,
	})
	result, err := fetcher.Fetch(context.Background(), "https://target.example/jobs/42?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	if result.Content != "# Software Engineer" || result.StatusCode != http.StatusOK ||
		result.RequestedURL != server.URL+"/https://target.example/jobs/42%3Flang=en" ||
		string(result.RawContent) != "# Software Engineer" {
		t.Fatalf("unexpected Jina response: %+v", result)
	}
	if result.RequestHeaders.Get("Authorization") != "" {
		t.Fatal("credencial do provedor armazenada nos diagnósticos")
	}
}

func TestJinaDoesNotReceiveCredentialQueryParameters(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	fetcher := NewJinaFetcher(JinaConfig{BaseURL: server.URL, AllowPrivateTargets: true})
	_, err := fetcher.Fetch(t.Context(), "https://target.example/jobs/42?lang=en&access_token=placeholder")
	if err == nil || calls.Load() != 0 {
		t.Fatalf("expected rejection before contacting provider; calls=%d", calls.Load())
	}
}

func TestJinaFetcherRetries429AndHonorsRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, "# Retry succeeded")
	}))
	defer server.Close()

	fetcher := NewJinaFetcher(JinaConfig{
		BaseURL: server.URL, MaxAttempts: 2, Timeout: 3 * time.Second,
		AllowPrivateTargets: true,
	})
	result, err := fetcher.Fetch(context.Background(), "https://target.example/jobs/42")
	if err != nil {
		t.Fatal(err)
	}
	if result.StatusCode != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("status=%d attempts=%d", result.StatusCode, calls.Load())
	}
	if result.Elapsed < 900*time.Millisecond {
		t.Fatalf("Retry-After was not respected: elapsed=%s", result.Elapsed)
	}
	if parseRetryAfter("2", time.Now()) != 2*time.Second {
		t.Fatal("numeric Retry-After was not parsed")
	}
}

func TestJinaFetcherTimeoutAndContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()

	fetcher := NewJinaFetcher(JinaConfig{
		BaseURL: server.URL, Timeout: 40 * time.Millisecond,
		ClientTimeout: 80 * time.Millisecond, AllowPrivateTargets: true,
	})
	_, err := fetcher.Fetch(context.Background(), "https://target.example/jobs/42")
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Fatalf("expected Jina timeout, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	cancelServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer cancelServer.Close()
	cancelFetcher := NewJinaFetcher(JinaConfig{BaseURL: cancelServer.URL, Timeout: time.Second, AllowPrivateTargets: true})
	errs := make(chan error, 1)
	go func() {
		_, fetchErr := cancelFetcher.Fetch(ctx, "https://target.example/jobs/42")
		errs <- fetchErr
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("Jina request did not reach test server")
	}
	cancel()
	if err := <-errs; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation error, got %v", err)
	}
}

func TestJinaFetcherEnforcesResponseLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "response exceeds limit")
	}))
	defer server.Close()

	fetcher := NewJinaFetcher(JinaConfig{BaseURL: server.URL, MaxBytes: 8, AllowPrivateTargets: true})
	_, err := fetcher.Fetch(context.Background(), "https://target.example/jobs/42")
	if err == nil || !strings.Contains(err.Error(), "exceeds configured limit") {
		t.Fatalf("expected response size error, got %v", err)
	}
}

func TestJinaFallbackUsesQualityAndExtractsMarkdown(t *testing.T) {
	markdown := fixture(t, "inhire-jina.mock.md")
	var jinaCalls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jinaCalls.Add(1)
		if r.Header.Get("X-No-Cache") != "true" || r.Header.Get("X-Respond-With") != "markdown" {
			t.Errorf("unexpected fallback headers: %v", r.Header)
		}
		_, _ = fmt.Fprint(w, markdown)
	}))
	defer jinaServer.Close()
	inhireHTML := fixture(t, "inhire-csr.html")
	gupyHTML := fixture(t, "gupy-job.html")
	originServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		body := inhireHTML
		if strings.Contains(r.URL.Path, "gupy") {
			body = gupyHTML
		}
		_, _ = fmt.Fprint(w, body)
	}))
	defer originServer.Close()

	engine := NewWithJina(FetchConfig{AllowPrivateAddresses: true}, JinaConfig{
		BaseURL: jinaServer.URL, NoCache: true, Format: "markdown",
		Timeout:             3 * time.Second,
		AllowPrivateTargets: true,
	})
	gupy := engine.Scrape(originServer.URL + "/gupy/jobs/12941424")
	if gupy.Status != "success" || gupy.FallbackUsed || jinaCalls.Load() != 0 {
		t.Fatalf("Gupy should succeed without Jina: result=%+v calls=%d", gupy, jinaCalls.Load())
	}

	inhire := engine.Scrape(originServer.URL + "/inhire/jobs/98765")
	if inhire.Status != "success" || !inhire.FallbackUsed || inhire.FetchMethod != "http+jina" {
		t.Fatalf("InHire fallback failed: %+v", inhire)
	}
	if inhire.Job.Title != "Senior Software Engineer" ||
		inhire.Job.Company != "Deloitte" ||
		!strings.Contains(inhire.Job.Description, "engineering team") {
		t.Fatalf("unexpected fallback fields: %+v", inhire.Job)
	}
	if inhire.BrowserRequired || inhire.Diagnostics.PossibleJSRequired ||
		!inhire.Attempts[0].Diagnostics.PossibleJSRequired {
		t.Fatalf("intermediate JavaScript diagnosis leaked into the final result: %+v", inhire)
	}
	if inhire.Job.Location != "São Paulo, Brazil" || inhire.Job.WorkplaceType != "Hybrid" ||
		inhire.Job.Seniority != "Senior" || inhire.Job.Title == "Deloitte careers" {
		t.Fatalf("Jina response title or job metadata was misread: %+v", inhire.Job)
	}
	if len(inhire.Job.Requirements) != 2 || inhire.Job.Requirements[0] != "Experience developing software with Go." ||
		len(inhire.Job.Responsibilities) != 2 || inhire.Job.Responsibilities[0] != "Build and maintain backend services." {
		t.Fatalf("markdown lists were not preserved: %+v", inhire.Job)
	}
	if inhire.Job.Description == "A Deloitte impulsiona o progresso." ||
		strings.Contains(inhire.Job.Description, "A Deloitte impulsiona") {
		t.Fatalf("institutional copy was used as the job description: %q", inhire.Job.Description)
	}
	if len(inhire.Job.Differentials) != 1 || len(inhire.Job.Benefits) != 1 {
		t.Fatalf("differentials and benefits were not extracted: %+v", inhire.Job)
	}
	if inhire.Job.ExternalID != "98765" || inhire.FieldSources["external_id"] != "url" {
		t.Fatalf("URL identifier source missing: job=%+v sources=%v", inhire.Job, inhire.FieldSources)
	}
	if !contains(inhire.InferredFields, "seniority") || inhire.FieldSources["seniority"] != "inferred" {
		t.Fatalf("inferred seniority was not marked: %+v sources=%v", inhire.InferredFields, inhire.FieldSources)
	}
	if inhire.HTTPElapsedMS < 0 || inhire.TotalElapsedMS < inhire.HTTPElapsedMS ||
		inhire.FallbackHTTPStatus != http.StatusOK || inhire.FallbackResponseSizeBytes == 0 {
		t.Fatalf("fallback diagnostics are incomplete: %+v", inhire)
	}
}

func TestScrapeObserverAndSuccessfulFallbackOwnTheirDiagnostics(t *testing.T) {
	var jinaCalls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jinaCalls.Add(1)
		if r.Header.Get("X-Respond-With") == "markdown" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, "temporary Markdown error")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><body><h1>Platform Engineer</h1><p class="company-name">Example Corp</p><section class="job-description">Design and maintain reliable services for customers across multiple products.</section></body></html>`)
	}))
	defer jinaServer.Close()
	origin := htmlServer(http.StatusOK, fixture(t, "inhire-csr.html"))
	defer origin.Close()

	var documents []Document
	var attempts []Attempt
	engine := NewWithJina(
		FetchConfig{AllowPrivateAddresses: true},
		JinaConfig{
			BaseURL: jinaServer.URL, Format: "all", MaxAttempts: 1,
			AllowPrivateTargets: true, NoCache: true,
		},
	)
	result, _ := engine.ScrapeWithObserver(context.Background(), origin.URL+"/jobs/123", ScrapeObserver{
		OnDocument: func(document Document) {
			documents = append(documents, document)
		},
		OnAttempt: func(_ Document, attempt Attempt, _ Result, assessment QualityAssessment) {
			attempts = append(attempts, attempt)
			if attempt.QualityScore != assessment.Score {
				t.Errorf("attempt score %d differs from its assessment %d", attempt.QualityScore, assessment.Score)
			}
		},
	})
	if result.Status != "success" || result.SelectedFetcher != "jina_html" ||
		result.BrowserRequired || result.Diagnostics.PossibleJSRequired ||
		result.Error != "" || result.FallbackError != "" {
		t.Fatalf("successful fallback retained intermediate errors/diagnostics: %+v", result)
	}
	if len(documents) != 3 || len(attempts) != 3 || jinaCalls.Load() != 2 {
		t.Fatalf("observer or fallback order incomplete: documents=%d attempts=%d calls=%d", len(documents), len(attempts), jinaCalls.Load())
	}
	if string(documents[0].RawContent) != fixture(t, "inhire-csr.html") ||
		string(documents[1].RawContent) != "temporary Markdown error" {
		t.Fatalf("observer did not receive untransformed response bytes: %+v", documents)
	}
	if attempts[0].Status != "javascript_required" || !attempts[0].Diagnostics.PossibleJSRequired ||
		attempts[1].Status != "fetch_failed" || attempts[2].Status != "success" ||
		attempts[2].QualityScore < 60 {
		t.Fatalf("attempt diagnostics were accumulated or incomplete: %+v", attempts)
	}
}

func TestMercadoLibreInstitutionalMetadataTriggersJinaFallback(t *testing.T) {
	html := []byte(`<html><head><title>Mercado Libre Careers</title><meta property="og:title" content="Mercado Libre Careers"><meta property="og:description" content="Conheça a nossa empresa e encontre oportunidades para transformar o comércio eletrônico."></head><body><div id="root"></div><script src="/app.js"></script></body></html>`)
	var jinaCalls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jinaCalls.Add(1)
		if r.Header.Get("X-Timeout") != "30" ||
			r.Header.Get("X-No-Cache") != "true" ||
			r.Header.Get("X-Respond-With") != "markdown" {
			t.Errorf("unexpected diagnostic Jina headers: %v", r.Header)
		}
		if !strings.Contains(r.URL.Path, "department=IT") ||
			!strings.Contains(r.URL.Path, "page=2") ||
			!strings.Contains(r.URL.Path, "id=45718772") {
			t.Errorf("Jina did not receive the original URL query: %q", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, "# Software Engineer\n\nCompany: Mercado Libre\n\n## Description\nWe are looking for a software engineer to design, build, and maintain services for our customers.")
	}))
	defer jinaServer.Close()
	originServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(html)
	}))
	defer originServer.Close()

	targetURL := originServer.URL + "/pt/positions?country=Brazil&department=IT&page=2&id=45718772"
	result := NewWithJina(
		FetchConfig{AllowPrivateAddresses: true},
		JinaConfig{BaseURL: jinaServer.URL, AllowPrivateTargets: true, Timeout: 30 * time.Second, NoCache: true},
	).Scrape(targetURL)
	if result.Status != "success" || result.SelectedFetcher != "jina_markdown" ||
		!result.FallbackUsed || jinaCalls.Load() != 1 {
		t.Fatalf("institutional page data did not trigger a successful fallback: result=%+v calls=%d", result, jinaCalls.Load())
	}
	if len(result.Attempts) < 2 || result.Attempts[0].Status == "success" ||
		!contains(result.Attempts[0].MissingRequiredFields, "title") ||
		!contains(result.Attempts[0].MissingRequiredFields, "description") ||
		!contains(result.Attempts[0].RejectedFields, "description") ||
		result.Attempts[0].ValidationResult == "success" {
		t.Fatalf("direct attempt diagnostics accepted insufficient page metadata: %+v", result.Attempts)
	}
	if len(result.Attempts[0].ExtractionMethods) == 0 ||
		result.Attempts[len(result.Attempts)-1].ValidationResult != "success" {
		t.Fatalf("per-attempt extraction diagnostics are incomplete: %+v", result.Attempts)
	}
}

func TestJinaFallbackFailureDoesNotStopBatchAndIncompleteIsNotSuccess(t *testing.T) {
	var calls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, "# Deloitte\n\nA Deloitte impulsiona o progresso.")
	}))
	defer jinaServer.Close()
	originServer := htmlServer(http.StatusOK, fixture(t, "inhire-csr.html"))
	defer originServer.Close()

	engine := NewWithJina(FetchConfig{AllowPrivateAddresses: true}, JinaConfig{BaseURL: jinaServer.URL, Format: "markdown", MaxAttempts: 1, AllowPrivateTargets: true})
	first := engine.Scrape(originServer.URL + "/jobs/first")
	second := engine.Scrape(originServer.URL + "/jobs/second")
	if first.Status != "extraction_failed" || first.FallbackError == "" {
		t.Fatalf("failed fallback should report exhausted strategies: %+v", first)
	}
	if second.Status != "extraction_failed" {
		t.Fatalf("institutional-only markdown must not be a successful job: %+v", second)
	}
	if calls.Load() != 2 {
		t.Fatalf("fallback error stopped processing later URLs: calls=%d", calls.Load())
	}
}

func TestJinaFallbackDoesNotRunForBlockedOrCaptchaPages(t *testing.T) {
	var calls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer jinaServer.Close()

	blockedServer := htmlServer(http.StatusForbidden, "<html><body>Access denied</body></html>")
	defer blockedServer.Close()
	blocked := NewWithJina(FetchConfig{AllowPrivateAddresses: true}, JinaConfig{BaseURL: jinaServer.URL}).Scrape(blockedServer.URL + "/jobs/123")
	if blocked.Status != "blocked" || blocked.FallbackUsed {
		t.Fatalf("blocked page used Jina fallback: %+v", blocked)
	}

	captchaServer := htmlServer(http.StatusOK, `<html><body><div class="g-recaptcha">Verify you are human</div><div id="root"></div><script src="/bundle.js"></script></body></html>`)
	defer captchaServer.Close()
	captcha := NewWithJina(FetchConfig{AllowPrivateAddresses: true}, JinaConfig{BaseURL: jinaServer.URL}).Scrape(captchaServer.URL + "/jobs/123")
	if captcha.Status != "blocked" || captcha.FallbackUsed || !captcha.Diagnostics.CaptchaDetected {
		t.Fatalf("CAPTCHA page used Jina fallback: %+v", captcha)
	}
	if calls.Load() != 0 {
		t.Fatalf("Jina should not be called for access-control pages; calls=%d", calls.Load())
	}
}

func TestJinaHTMLExperimentalFormat(t *testing.T) {
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Respond-With") != "html" {
			t.Errorf("format header = %q, want html", r.Header.Get("X-Respond-With"))
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><body><h1>Platform Engineer</h1><p class="company-name">Example Corp</p><div class="job-description">We are looking for a platform engineer to build reliable services.</div></body></html>`)
	}))
	defer jinaServer.Close()
	originServer := htmlServer(http.StatusOK, `<html><body><div id="root"></div><script src="/bundle.js"></script></body></html>`)
	defer originServer.Close()

	engine := NewWithJina(FetchConfig{AllowPrivateAddresses: true}, JinaConfig{BaseURL: jinaServer.URL, Format: "html", AllowPrivateTargets: true})
	result := engine.Scrape(originServer.URL + "/jobs/123")
	if result.Status != "success" || result.ExtractionMethods[len(result.ExtractionMethods)-1] != "jina_html" {
		t.Fatalf("HTML fallback not extracted: %+v", result)
	}
}

func TestJinaTextFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Respond-With") != "text" {
			t.Errorf("format header = %q, want text", r.Header.Get("X-Respond-With"))
		}
		_, _ = fmt.Fprint(w, "Role: Software Engineer\nRequirements\nExperience with Go")
	}))
	defer server.Close()

	fetcher := NewJinaFetcher(JinaConfig{
		BaseURL: server.URL, Format: "text", AllowPrivateTargets: true,
	})
	document, err := fetcher.FetchDocument(context.Background(), "https://target.example/jobs/42")
	if err != nil {
		t.Fatal(err)
	}
	if document.Format != FormatText || string(document.Raw) != "Role: Software Engineer\nRequirements\nExperience with Go" {
		t.Fatalf("unexpected text document: %+v", document)
	}
}

func TestJinaFallbackUsesConsecutiveFormatsThenStops(t *testing.T) {
	var formats []string
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		format := r.Header.Get("X-Respond-With")
		formats = append(formats, format)
		switch format {
		case "markdown":
			_, _ = fmt.Fprint(w, "# Example Careers\n\nAbout our company and its products.")
		case "html":
			_, _ = fmt.Fprint(w, `<html><body><main><h1>Platform Engineer</h1><p class="company-name">Example Corp</p><section class="job-description">We are looking for a platform engineer to design and maintain reliable customer-facing services.</section><h2>Requirements</h2><ul><li>Experience with Go</li></ul></main></body></html>`)
		case "text":
			t.Errorf("text fallback ran after success")
		}

	}))
	defer jinaServer.Close()
	originServer := htmlServer(http.StatusOK, `<html><body><div id="root"></div><div class="skeleton"></div><script src="/bundle.js"></script></body></html>`)
	defer originServer.Close()

	engine := NewWithJina(
		FetchConfig{AllowPrivateAddresses: true},
		JinaConfig{BaseURL: jinaServer.URL, AllowPrivateTargets: true},
	)
	result := engine.Scrape(originServer.URL + "/jobs/123")
	if result.Status != "success" || result.SelectedFetcher != "jina_html" {
		t.Fatalf("multi-format fallback did not reach successful HTML: %+v", result)
	}
	if len(result.Attempts) != 3 || len(formats) != 2 ||
		formats[0] != "markdown" || formats[1] != "html" {
		t.Fatalf("unexpected strategy attempts/order: attempts=%+v formats=%v", result.Attempts, formats)
	}
}

func TestAllJinaFormatsCanFailWithoutDiscardingThePartialResult(t *testing.T) {
	var calls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, "About the company\nOur mission is to help customers.")
	}))
	defer jinaServer.Close()
	originServer := htmlServer(http.StatusOK, `<html><body><div id="root"></div><div class="skeleton"></div><script src="/bundle.js"></script></body></html>`)
	defer originServer.Close()

	engine := NewWithJina(
		FetchConfig{AllowPrivateAddresses: true},
		JinaConfig{BaseURL: jinaServer.URL, MaxAttempts: 1, AllowPrivateTargets: true},
	)
	result := engine.Scrape(originServer.URL + "/jobs/123")
	if result.Status != "extraction_failed" || result.Quality.Sufficient ||
		len(result.Attempts) != 4 || calls.Load() != 3 {
		t.Fatalf("failed fallbacks lost the partial result or did not exhaust strategies: result=%+v calls=%d", result, calls.Load())
	}

}

func TestJinaReceivesOriginalURLAndQueryAfterDirectRedirect(t *testing.T) {
	var origin *httptest.Server
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jobs/start" {
			http.Redirect(w, r, origin.URL+"/jobs/final", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body><div id="root"></div><script src="/bundle.js"></script></body></html>`)
	}))
	defer origin.Close()
	jina := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/jobs/start?") ||
			!strings.Contains(r.URL.Path, "country=Brazil") ||
			!strings.Contains(r.URL.Path, "page=2") {
			t.Errorf("Jina did not receive the original URL and query: %q", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, "# Platform Engineer\n\nCompany: Example Corp\n\n## Description\nWe are looking for a platform engineer to build and maintain reliable customer-facing services.")
	}))
	defer jina.Close()

	originalURL := origin.URL + "/jobs/start?country=Brazil&department=IT&page=2&id=45718772"
	engine := NewWithJina(
		FetchConfig{AllowPrivateAddresses: true},
		JinaConfig{BaseURL: jina.URL, Format: "markdown", AllowPrivateTargets: true},
	)
	result := engine.Scrape(originalURL)
	if result.Status != "success" || result.SelectedFetcher != "jina_markdown" {
		t.Fatalf("fallback using validated final URL failed: %+v", result)
	}
}
