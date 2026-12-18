package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExtractionFixtures(t *testing.T) {
	tests := []struct {
		name        string
		fixture     string
		status      string
		title       string
		method      string
		wantJSONLD  bool
		wantHydrate bool
	}{
		{"JSON-LD", "jsonld.html", "success", "Software Engineer", "json_ld", true, false},
		{"JSON-LD graph", "graph.html", "success", "Graph Engineer", "json_ld", true, false},
		{"invalid JSON-LD", "invalid-jsonld.html", "partial", "Visible Role", "html", true, false},
		{"hydration", "hydration.html", "success", "Hydrated Engineer", "hydration", false, true},
		{"metadata", "metadata.html", "success", "Metadata Engineer", "metadata", false, false},
		{"static HTML", "static-job.html", "success", "Platform Engineer", "html", false, false},
		{"no job data", "empty.html", "extraction_failed", "", "", false, false},
		{"login page", "login.html", "login_required", "", "", false, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := fixture(t, test.fixture)
			server := htmlServer(http.StatusOK, body)
			defer server.Close()

			target := server.URL + "/jobs/test"
			if test.fixture == "empty.html" {
				target = server.URL
			}
			result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(target)
			if result.Status != test.status {
				t.Fatalf("status = %q, want %q; error=%s", result.Status, test.status, result.Error)
			}
			if result.Job.Title != test.title {
				t.Fatalf("title = %q, want %q", result.Job.Title, test.title)
			}
			if test.method != "" && !contains(result.ExtractionMethods, test.method) {
				t.Fatalf("methods = %v, want %q", result.ExtractionMethods, test.method)
			}
			if result.Diagnostics.JSONLDFound != test.wantJSONLD {
				t.Fatalf("json_ld_found = %v, want %v", result.Diagnostics.JSONLDFound, test.wantJSONLD)
			}
			if result.Diagnostics.HydrationDataFound != test.wantHydrate {
				t.Fatalf("hydration_data_found = %v, want %v", result.Diagnostics.HydrationDataFound, test.wantHydrate)
			}
			if test.name == "invalid JSON-LD" && len(result.Diagnostics.Limitations) == 0 {
				t.Fatal("expected invalid JSON-LD limitation")
			}
			if test.name == "JSON-LD" {
				if result.Job.WorkplaceType != "Remote" || result.Job.SalaryMin == nil || *result.Job.SalaryMin != 10000 {
					t.Fatalf("structured workplace/salary not extracted correctly: %+v", result.Job)
				}
			}
			if test.name == "static HTML" && (len(result.Job.Requirements) != 2 || result.Job.Requirements[0] != "Go experience") {
				t.Fatalf("HTML requirements not extracted as list items: %v", result.Job.Requirements)
			}
		})
	}
}

func TestCapturedInHireCSRPage(t *testing.T) {
	server := htmlServer(http.StatusOK, fixture(t, "inhire-csr.html"))
	defer server.Close()

	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL + "/jobs/123")
	if result.Status != "javascript_required" || result.Confidence != "high" {
		t.Fatalf("InHire skeleton should be high-confidence client-rendered: %+v", result)
	}
	if !result.BrowserRequired || !result.Diagnostics.PossibleJSRequired {
		t.Fatalf("browser requirement diagnostics missing: %+v", result)
	}
	if result.Job.Title != "" || result.Job.Description != "" {
		t.Fatalf("institutional metadata was treated as job content: %+v", result.Job)
	}
	if !contains(result.Reasons, "loading skeleton or placeholder detected") ||
		!contains(result.Reasons, `element with aria-busy="true" detected`) ||
		!contains(result.Reasons, "noscript message requests JavaScript") ||
		!contains(result.Reasons, "external JavaScript bundle referenced") {
		t.Fatalf("expected combined CSR evidence, got %v", result.Reasons)
	}
	if !contains(result.Diagnostics.MissingFields, "title") ||
		!contains(result.Diagnostics.MissingFields, "description") {
		t.Fatalf("missing fields not reported: %v", result.Diagnostics.MissingFields)
	}
}

func TestCapturedGupyJobStillExtracts(t *testing.T) {
	server := htmlServer(http.StatusOK, fixture(t, "gupy-job.html"))
	defer server.Close()

	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL + "/jobs/12941424")
	if result.Status != "success" {
		t.Fatalf("Gupy job page should remain extractable: status=%q job=%+v", result.Status, result.Job)
	}
	if result.Job.Title != "Engenharia de Software Fullstack Jr | Exclusiva PCD" {
		t.Fatalf("unexpected Gupy job title: %q", result.Job.Title)
	}
	if !strings.Contains(result.Job.Company, "Unibanco") {
		t.Fatalf("company was not taken from job data: %q", result.Job.Company)
	}
	if !strings.Contains(strings.ToLower(result.Job.Description), "estamos em busca") {
		t.Fatalf("institutional description was not replaced with role content: %q", result.Job.Description)
	}
	if result.Status == "javascript_required" || result.BrowserRequired {
		t.Fatalf("Gupy hydration data was mistaken for a JS-only page: %+v", result)
	}
}

func TestCapturedGupyAndInHireRegressionPages(t *testing.T) {
	tests := []struct {
		name       string
		file       string
		wantStatus string
		wantTitle  string
	}{
		{"Gupy job page", "gupy-job.html", "success", "Engenharia de Software Fullstack Jr"},
		{"InHire JavaScript shell", "inhire-csr.html", "javascript_required", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := htmlServer(http.StatusOK, fixture(t, test.file))
			defer server.Close()
			result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL + "/jobs/regression")
			if result.Status != test.wantStatus {
				t.Fatalf("status = %q, want %q; title=%q", result.Status, test.wantStatus, result.Job.Title)
			}
			if test.wantTitle != "" && !strings.Contains(result.Job.Title, test.wantTitle) {
				t.Fatalf("title = %q, want it to contain %q", result.Job.Title, test.wantTitle)
			}
			if test.wantTitle == "" && (result.Job.Title != "" || result.Job.Description != "") {
				t.Fatalf("institutional content was classified as a job: %+v", result.Job)
			}
		})
	}
}

func TestManualJinaMarkdownExtractsMainJobOffline(t *testing.T) {
	tests := []struct {
		name                 string
		fixture              string
		targetURL            string
		title                string
		wantRequirements     bool
		wantResponsibilities bool
	}{
		{
			name:                 "Mercado Livre",
			fixture:              "meli-jina.manual.md",
			targetURL:            "https://careers-meli.mercadolibre.com/pt/positions?country=Brazil&department=IT&page=2&id=45718772",
			title:                "Engenheiro de Software Pleno - Mercado Pago",
			wantRequirements:     true,
			wantResponsibilities: true,
		},
		{
			name:                 "InHire",
			fixture:              "inhire-jina.manual.md",
			targetURL:            "https://deloitte.inhire.app/vagas/5f937d8b-eb10-49a1-892f-f806579af64a/desenvolvedora-fullstack-c-net-e-angular-pleno-sao-paulo",
			title:                "Desenvolvedor(a) FullStack (C#, .NET e Angular) Pleno - São Paulo",
			wantRequirements:     true,
			wantResponsibilities: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			job, sources, _ := extractMarkdownJob(fixture(t, test.fixture), test.targetURL)
			if job.Title != test.title || sources["title"] != "jina_markdown" {
				t.Fatalf("unexpected extracted title/source: %q, %v", job.Title, sources)
			}
			if !isRelevantJobDescription(job.Description, sources["description"]) {
				t.Fatalf("relevant job description missing: %q", job.Description)
			}
			if test.wantRequirements && len(job.Requirements) == 0 {
				t.Fatal("job requirements were not extracted")
			}
			if test.wantResponsibilities && len(job.Responsibilities) == 0 {
				t.Fatal("job responsibilities were not extracted")
			}
			combined := strings.ToLower(job.Description + " " +
				strings.Join(job.Requirements, " ") + " " +
				strings.Join(job.Responsibilities, " "))
			for _, excluded := range []string{
				"vagas similares", "líder de equipe de operações logísticas",
				"about the company", "mais de 150 países",
				"personal data", "captcha",
			} {
				if strings.Contains(combined, excluded) {
					t.Errorf("unrelated content %q leaked into the job", excluded)
				}
			}
			if job.WorkplaceType == "" {
				t.Fatalf("workplace modality was not extracted from the document: %+v", job)
			}
			if test.name == "Mercado Livre" &&
				(!contains(job.ExternalIDs, "45718772") || !contains(job.ExternalIDs, "129465")) {
				t.Fatalf("URL and document identifiers were not preserved separately: %v", job.ExternalIDs)
			}
			if test.name == "InHire" &&
				(!contains(job.ExternalIDs, "5f937d8b-eb10-49a1-892f-f806579af64a") ||
					contains(job.ExternalIDs, "desenvolvedora-fullstack-c-net-e-angular-pleno-sao-paulo")) {
				t.Fatalf("UUID candidate or slug handling is incorrect: %v", job.ExternalIDs)
			}
		})
	}
}

func TestMarkdownExternalIDsDoNotTreatSlugsAsIDs(t *testing.T) {
	job, _, _ := extractMarkdownJob(
		"# Senior Software Engineer\n\nA role to build and maintain software services.",
		"https://example.test/jobs/senior-software-engineer?campaign=summer",
	)
	if len(job.ExternalIDs) != 0 || job.ExternalID != "" {
		t.Fatalf("slug or unrelated query was classified as an ID: %+v", job)
	}

	ids := identifiersFromURL("https://example.test/jobs/42?jobId=REQ-77&page=2")
	if !contains(ids, "42") || !contains(ids, "REQ-77") || contains(ids, "2") {
		t.Fatalf("unexpected URL ID candidates: %v", ids)
	}
}

func TestStructuredSourcesWinConflictsAndComplement(t *testing.T) {
	body := `<!doctype html><html><head>
<meta property="og:title" content="Metadata Title">
<meta name="job:location" content="Lisbon">
<script type="application/ld+json">{"@type":"JobPosting","title":"Structured Title","hiringOrganization":{"name":"Structured Co"}}</script>
</head><body><h1>HTML Title</h1></body></html>`
	server := htmlServer(http.StatusOK, body)
	defer server.Close()

	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
	if result.Job.Title != "Structured Title" {
		t.Fatalf("higher-priority title was overwritten: %q", result.Job.Title)
	}
	if result.Job.Location != "Lisbon" || result.FieldSources["location"] != "metadata" {
		t.Fatalf("metadata did not complement missing fields: location=%q sources=%v", result.Job.Location, result.FieldSources)
	}
	if result.FieldSources["title"] != "json_ld" {
		t.Fatalf("title source = %q, want json_ld", result.FieldSources["title"])
	}
}

func TestHydrationFlightPayloadAndUnsupportedScript(t *testing.T) {
	body := `<html><head><script>self.__next_f.push([1,"{\"title\":\"Flight Developer\",\"description\":\"Flight role\",\"company\":\"Flight Co\"}"]);</script>
<script>window.__NUXT__ = {job: {title: 'Unsupported'}};</script></head><body></body></html>`
	server := htmlServer(http.StatusOK, body)
	defer server.Close()

	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
	if result.Job.Title != "Flight Developer" || !result.Diagnostics.HydrationDataFound {
		t.Fatalf("flight payload not extracted: job=%+v diagnostics=%+v", result.Job, result.Diagnostics)
	}
	if len(result.Diagnostics.Limitations) == 0 {
		t.Fatal("expected limitation for unsupported JavaScript object syntax")
	}
}

func TestHydrationDoesNotClassifyInstitutionalTitleAndDescriptionAsJob(t *testing.T) {
	body := `<html><head><script>window.__INITIAL_STATE__ = {"page":{"title":"Careers","description":"Welcome to our company careers and learn about our mission.","company":"Example Corp"}};</script></head><body></body></html>`
	server := htmlServer(http.StatusOK, body)
	defer server.Close()

	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
	if !result.Diagnostics.HydrationDataFound || result.Job.Title != "" || result.Job.Description != "" ||
		result.Status == "success" {
		t.Fatalf("institutional hydration object was classified as a job: %+v", result)
	}
}

func TestPageClassificationAndRequestFailures(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprintf("http-%d", status), func(t *testing.T) {
			server := htmlServer(status, "<html><body>Access denied</body></html>")
			defer server.Close()
			result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
			if result.Status != "blocked" || result.HTTPStatus != status {
				t.Fatalf("result = status %q http %d", result.Status, result.HTTPStatus)
			}
		})
	}

	t.Run("server error", func(t *testing.T) {
		server := htmlServer(http.StatusInternalServerError, "<html><body>Unavailable</body></html>")
		defer server.Close()
		result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
		if result.Status != "fetch_failed" || result.HTTPStatus != http.StatusInternalServerError {
			t.Fatalf("server error result = %+v", result)
		}
	})

	t.Run("authentication required", func(t *testing.T) {
		var jinaCalls atomic.Int32
		jinaServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			jinaCalls.Add(1)
		}))
		defer jinaServer.Close()
		origin := htmlServer(http.StatusUnauthorized, "<html><body>Restricted</body></html>")
		defer origin.Close()
		result := NewWithJina(
			FetchConfig{AllowPrivateAddresses: true},
			JinaConfig{BaseURL: jinaServer.URL, AllowPrivateTargets: true},
		).Scrape(origin.URL)
		if result.Status != "login_required" || result.FallbackUsed || jinaCalls.Load() != 0 {
			t.Fatalf("authentication response was retried through Jina: result=%+v calls=%d", result, jinaCalls.Load())
		}
	})

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(200 * time.Millisecond)
			fmt.Fprintln(w, "<html></html>")
		}))
		defer server.Close()
		result := New(FetchConfig{Timeout: 40 * time.Millisecond, AllowPrivateAddresses: true}).Scrape(server.URL)
		if result.Status != "fetch_failed" || !strings.Contains(result.Error, "request failed") {
			t.Fatalf("timeout result = %+v", result)
		}
	})
}

func TestPlainTextExtractionAndQualityAssessment(t *testing.T) {
	text := `Role: Platform Engineer
Company: Example Corp
Description
We are looking for a platform engineer to design and maintain reliable services.
Responsibilities
Build and operate backend services.
Requirements
Experience with Go and HTTP.`
	job, sources, evidence := extractPlainTextJob(text, "https://example.test/jobs/42")
	if !evidence || job.Title != "Platform Engineer" || job.Company != "Example Corp" ||
		!strings.Contains(job.Description, "design and maintain") ||
		len(job.Responsibilities) != 1 || len(job.Requirements) != 1 {
		t.Fatalf("plain text extraction incomplete: job=%+v sources=%v evidence=%t", job, sources, evidence)
	}

	result := Result{Job: job, FieldSources: sources, SemanticEvidence: evidence}
	quality := (jobQualityValidator{}).Validate(result)
	if !quality.Sufficient || quality.Score < 60 {
		t.Fatalf("valid role text did not meet quality requirements: %+v", quality)
	}
	result.Job.Title = "Company Careers"
	result.Job.Description = "About us: we build products for our customers."
	quality = (jobQualityValidator{}).Validate(result)
	if quality.Sufficient || len(quality.RejectionReasons) == 0 {
		t.Fatalf("institutional content passed job quality assessment: %+v", quality)
	}
}

func TestQualityScoreIgnoresInstitutionalFieldsAndURLIdentifiers(t *testing.T) {
	validator := jobQualityValidator{}
	institutional := Result{
		Job: Job{
			Title: "Deloitte", Company: "Deloitte",
			Description: "A Deloitte impulsiona o progresso.",
			ExternalID:  "12345", ExternalIDs: []string{"12345"},
		},
		FieldSources:     map[string]string{"title": "metadata", "description": "metadata", "external_id": "url"},
		SemanticEvidence: true,
	}
	quality := validator.Validate(institutional)
	if quality.Sufficient || quality.Score != 15 || contains(quality.Evidence, "specific title") ||
		contains(quality.Evidence, "relevant description") {
		t.Fatalf("institutional content or URL identifiers affected quality: %+v", quality)
	}

	valid := Result{
		Job: Job{
			Title:            "Platform Engineer",
			Description:      "Build reliable services for customers across the company.",
			Requirements:     []string{"About our company"},
			Responsibilities: []string{"Loading..."},
			ExternalIDs:      []string{"98765"},
		},
		FieldSources:     map[string]string{"title": "jina_markdown", "description": "jina_markdown"},
		SemanticEvidence: true,
	}
	quality = validator.Validate(valid)
	if !quality.Sufficient || contains(quality.Evidence, "requirements") ||
		contains(quality.Evidence, "responsibilities") {
		t.Fatalf("rejected list content contributed to quality: %+v", quality)
	}
}

func TestJobNormalizerConsolidatesFieldsAndRejectsConflictingTitles(t *testing.T) {
	normalizer := jobResultNormalizer{}
	current := Result{
		Job:               Job{Title: "Platform Engineer", Company: "Meta Careers"},
		FieldSources:      map[string]string{"title": "metadata", "company": "metadata"},
		ExtractionMethods: []string{"metadata"},
		SemanticEvidence:  true,
	}
	next := Result{
		Job: Job{
			Title: "Platform Engineer", Description: "Design and operate reliable software services for customers.",
			Company:      "Example Corp",
			Requirements: []string{"Experience with Go", "Experience with Go"},
		},
		FieldSources:      map[string]string{"title": "jina_markdown", "company": "jina_markdown", "description": "jina_markdown", "requirements": "jina_markdown"},
		ExtractionMethods: []string{"jina_markdown"},
		SemanticEvidence:  true,
	}
	merged := normalizer.Merge(current, next)
	if merged.Job.Description == "" || len(merged.Job.Requirements) != 1 ||
		merged.FieldSources["title"] != "jina_markdown" || merged.Job.Company != "Example Corp" ||
		merged.FieldSources["company"] != "jina_markdown" || !contains(merged.ExtractionMethods, "jina_markdown") {
		t.Fatalf("fields were not consolidated with provenance: %+v sources=%v", merged.Job, merged.FieldSources)
	}

	next.Job.Title = "Different Role"
	conflicted := normalizer.Merge(current, next)
	if conflicted.Job.Title != current.Job.Title || conflicted.Job.Description != "" ||
		len(conflicted.Diagnostics.Limitations) == 0 {
		t.Fatalf("conflicting entities were silently mixed: %+v", conflicted)
	}
}

func TestDefaultJinaStrategyOrder(t *testing.T) {
	engine := NewWithJina(FetchConfig{}, JinaConfig{})
	want := []string{"direct_http", "jina_markdown", "jina_html", "jina_text"}
	if len(engine.fetchers) != len(want) {
		t.Fatalf("fetcher count = %d, want %d", len(engine.fetchers), len(want))
	}
	for index, fetcher := range engine.fetchers {
		if fetcher.Name() != want[index] {
			t.Fatalf("fetcher[%d] = %q, want %q", index, fetcher.Name(), want[index])
		}
	}
}

func TestScraperRateLimitAppliesAcrossURLRuns(t *testing.T) {
	var requestTimes []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestTimes = append(requestTimes, time.Now())
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body><main><h1>Platform Engineer</h1><p class="company-name">Example Corp</p><div class="job-description">We are looking for a platform engineer to design and maintain reliable customer-facing services.</div></main></body></html>`)
	}))
	defer server.Close()

	engine := NewWithFetchers(
		[]DocumentFetcher{NewDirectHTTPFetcher(FetchConfig{AllowPrivateAddresses: true})},
		EngineConfig{RateLimit: 20 * time.Millisecond},
	)
	for _, path := range []string{"/jobs/1", "/jobs/2"} {
		if result := engine.Scrape(server.URL + path); result.Status != "success" {
			t.Fatalf("unexpected extraction result: %+v", result)
		}
	}
	if len(requestTimes) != 2 || requestTimes[1].Sub(requestTimes[0]) < 18*time.Millisecond {
		t.Fatalf("rate limit was not shared across URL runs: %v", requestTimes)
	}
}

func TestCaptchaAndJobPageExtractionFailure(t *testing.T) {
	captcha := htmlServer(http.StatusOK, "<html><body><div class='g-recaptcha'>Verify you are human</div></body></html>")
	defer captcha.Close()
	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(captcha.URL)
	if result.Status != "blocked" || !result.Diagnostics.CaptchaDetected {
		t.Fatalf("captcha result = %+v", result)
	}

	captchaWithJob := htmlServer(http.StatusOK, `<html><body><div class="g-recaptcha">Verify you are human</div><main><h1>Platform Engineer</h1><p class="company-name">Example Corp</p><div class="job-description">We are looking for a platform engineer to design and maintain customer-facing software services.</div></main></body></html>`)
	defer captchaWithJob.Close()
	result = New(FetchConfig{AllowPrivateAddresses: true}).Scrape(captchaWithJob.URL + "/jobs/123")
	if result.Status != "blocked" || result.Quality.Sufficient {
		t.Fatalf("job-like content overrode an access restriction: %+v", result)
	}

	jobPage := htmlServer(http.StatusOK, "<html><body><p>Job opportunity</p></body></html>")
	defer jobPage.Close()
	result = New(FetchConfig{AllowPrivateAddresses: true}).Scrape(jobPage.URL + "/jobs/123")
	if result.Status != "extraction_failed" {
		t.Fatalf("unextractable job page status = %q", result.Status)
	}
}

func TestJavaScriptHypothesisAndInvalidURL(t *testing.T) {
	server := htmlServer(http.StatusOK, `<html><body><div id="__next"></div><script src="/bundle.js"></script></body></html>`)
	defer server.Close()
	result := New(FetchConfig{AllowPrivateAddresses: true}).Scrape(server.URL)
	if result.Status != "javascript_required" || result.Confidence != "low" ||
		!result.BrowserRequired || !result.Diagnostics.PossibleJSRequired {
		t.Fatalf("expected JavaScript-required hypothesis, got %+v", result)
	}

	medium := htmlServer(http.StatusOK, `<html><body><div id="root"><div class="skeleton" aria-busy="true"></div></div></body></html>`)
	defer medium.Close()
	result = New(FetchConfig{AllowPrivateAddresses: true}).Scrape(medium.URL)
	if result.Status != "javascript_required" || result.Confidence != "medium" || !result.BrowserRequired {
		t.Fatalf("expected medium-confidence JavaScript hypothesis, got %+v", result)
	}

	rootOnly := htmlServer(http.StatusOK, `<html><body><div id="root"></div></body></html>`)
	defer rootOnly.Close()
	result = New(FetchConfig{AllowPrivateAddresses: true}).Scrape(rootOnly.URL)
	if result.Status == "javascript_required" {
		t.Fatalf("empty root alone should not be conclusive: %+v", result)
	}

	result = New(FetchConfig{}).Scrape("file:///etc/passwd")
	if result.Status != "request_failed" {
		t.Fatalf("invalid scheme status = %q, want request_failed", result.Status)
	}
}

func TestFetcherSizeLimitAndContentType(t *testing.T) {
	server := htmlServer(http.StatusOK, "<html><body>long page</body></html>")
	defer server.Close()
	result := New(FetchConfig{MaxBytes: 10, AllowPrivateAddresses: true}).Scrape(server.URL)
	if result.Status != "fetch_failed" || !strings.Contains(result.Error, "exceeds configured limit") {
		t.Fatalf("size limit result = %+v", result)
	}

	jsonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"ok":true}`)
	}))
	defer jsonServer.Close()
	result = New(FetchConfig{AllowPrivateAddresses: true}).Scrape(jsonServer.URL)
	if result.Status != "fetch_failed" || !strings.Contains(result.Error, "unsupported content type") {
		t.Fatalf("content type result = %+v", result)
	}
}

func TestRedirectLimit(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jobs/final" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintln(w, "<html><body><h1>Redirected Engineer</h1></body></html>")
			return
		}
		http.Redirect(w, r, server.URL+"/jobs/final", http.StatusFound)
	}))
	defer server.Close()
	result := New(FetchConfig{MaxRedirects: 1, AllowPrivateAddresses: true}).Scrape(server.URL)
	if result.Status != "partial" {
		t.Fatalf("single redirect should succeed: %+v", result)
	}

	var redirectLoop *httptest.Server
	redirectLoop = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectLoop.URL+"/again", http.StatusFound)
	}))
	defer redirectLoop.Close()
	result = New(FetchConfig{MaxRedirects: 1, AllowPrivateAddresses: true}).Scrape(redirectLoop.URL)
	if result.Status != "fetch_failed" || !strings.Contains(result.Error, "redirect limit") {
		t.Fatalf("redirect result = %+v", result)
	}
}

func TestFetcherRetriesTransientResponsesAndRejectsUnsafeTargets(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>ok</body></html>")
	}))
	defer server.Close()

	fetcher := NewFetcher(FetchConfig{AllowPrivateAddresses: true, MaxRetries: 1})
	result, err := fetcher.FetchContext(context.Background(), server.URL)
	if err != nil || result.StatusCode != http.StatusOK || calls != 2 {
		t.Fatalf("transient response was not retried: result=%+v calls=%d err=%v", result, calls, err)
	}

	secureFetcher := NewFetcher(FetchConfig{})
	if _, err := secureFetcher.FetchContext(context.Background(), "http://127.0.0.1/"); err == nil ||
		!strings.Contains(err.Error(), "non-public IP") {
		t.Fatalf("private target was not rejected: %v", err)
	}
	redirectURL, _ := url.Parse("http://169.254.169.254/latest/meta-data/")
	err = secureFetcher.client.CheckRedirect(&http.Request{URL: redirectURL}, nil)
	if err == nil || !strings.Contains(err.Error(), "unsafe redirect") {
		t.Fatalf("unsafe redirect was not rejected: %v", err)
	}

	var remoteCalls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		remoteCalls.Add(1)
	}))
	defer remote.Close()
	blockedTarget := NewWithJina(FetchConfig{}, JinaConfig{BaseURL: remote.URL}).Scrape("http://127.0.0.1:8080/jobs/1")
	if len(blockedTarget.Attempts) != 1 || remoteCalls.Load() != 0 {
		t.Fatalf("private target continued into remote fallbacks: result=%+v calls=%d", blockedTarget, remoteCalls.Load())
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func htmlServer(status int, body string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
