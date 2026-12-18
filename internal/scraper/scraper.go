package scraper

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

type Scraper struct {
	fetchers     []DocumentFetcher
	engineConfig EngineConfig
	rateLimiter  *rateLimiter
}

type ScrapeObserver struct {
	OnDocument func(Document)
	OnAttempt  func(Document, Attempt, Result, QualityAssessment)
}

func New(config FetchConfig) *Scraper {
	return NewWithFetchers([]DocumentFetcher{NewDirectHTTPFetcher(config)}, EngineConfig{})
}

func NewWithJina(fetchConfig FetchConfig, jinaConfig JinaConfig) *Scraper {
	return NewWithJinaAndEngine(fetchConfig, jinaConfig, EngineConfig{})
}

func NewWithJinaAndEngine(fetchConfig FetchConfig, jinaConfig JinaConfig, engineConfig EngineConfig) *Scraper {
	fetchers := []DocumentFetcher{NewDirectHTTPFetcher(fetchConfig)}
	formats := []string{jinaConfig.Format}
	if jinaConfig.Format == "" || jinaConfig.Format == "all" {
		formats = []string{"markdown", "html", "text"}
	}
	for _, format := range formats {
		config := jinaConfig
		config.Format = format
		fetchers = append(fetchers, NewJinaReaderFetcher(config))
	}
	return NewWithFetchers(fetchers, engineConfig)
}

func NewWithFetchers(fetchers []DocumentFetcher, config EngineConfig) *Scraper {
	if config.GlobalTimeout <= 0 {
		config.GlobalTimeout = 180 * time.Second
	}
	if config.AttemptTimeout <= 0 {
		config.AttemptTimeout = 45 * time.Second
	}
	var limiter *rateLimiter
	if config.RateLimit > 0 {
		limiter = &rateLimiter{interval: config.RateLimit}
	}
	return &Scraper{fetchers: append([]DocumentFetcher(nil), fetchers...), engineConfig: config, rateLimiter: limiter}
}

func (s *Scraper) Scrape(rawURL string) Result {
	result, _ := s.ScrapeWithOptions(context.Background(), rawURL)
	return result
}

func (s *Scraper) ScrapeWithHTML(rawURL string) (Result, string) {
	return s.ScrapeWithOptions(context.Background(), rawURL)
}

func (s *Scraper) ScrapeContext(ctx context.Context, rawURL string) Result {
	result, _ := s.ScrapeWithOptions(ctx, rawURL)
	return result
}

func (s *Scraper) ScrapeWithOptions(ctx context.Context, rawURL string) (Result, string) {
	return s.scrapeWithObserver(ctx, rawURL, ScrapeObserver{})
}

func (s *Scraper) ScrapeWithObserver(ctx context.Context, rawURL string, observer ScrapeObserver) (Result, string) {
	return s.scrapeWithObserver(ctx, rawURL, observer)
}

func (s *Scraper) scrapeWithObserver(ctx context.Context, rawURL string, observer ScrapeObserver) (Result, string) {
	started := time.Now()
	initial := initialResult(rawURL)
	parsedURL, parseErr := url.ParseRequestURI(rawURL)
	if parseErr != nil || validateTargetURL(context.Background(), parsedURL, true) != nil {
		result := initial
		result.Error = "invalid URL: expected an absolute HTTP or HTTPS URL without user information"
		result.Quality = jobQualityValidator{}.Validate(result)
		result.QualityScore = result.Quality.Score
		result.ElapsedMS = time.Since(started).Milliseconds()
		result.TotalElapsedMS = result.ElapsedMS
		return result, ""
	}
	var originalHTML string
	engine := FallbackEngine[Result]{
		Fetchers:   s.fetchers,
		Extractors: []Extractor[Result]{jobDocumentExtractor{}},
		Validator:  jobQualityValidator{},
		Normalizer: jobResultNormalizer{},
		Config:     s.engineConfig,
		Wait:       s.rateLimiter.Wait,
		Stop: func(result Result) bool {
			return result.Status == "blocked" || result.Status == "login_required" || result.Status == "ambiguous" ||
				result.Diagnostics.CaptchaDetected || result.Diagnostics.LoginRequired
		},
		StopOnFetchError: func(err error) bool {
			return strings.Contains(err.Error(), "unsafe URL") ||
				strings.Contains(err.Error(), "unsafe redirect") ||
				strings.Contains(err.Error(), "unsafe target URL") ||
				strings.Contains(err.Error(), "invalid URL")
		},
		AttemptError: func(result Result) string {
			return result.Error
		},
		AttemptStatus: func(result Result) string {
			switch result.Status {
			case "blocked", "login_required", "javascript_required", "partial",
				"insufficient_content", "extraction_failed", "fetch_failed", "ambiguous":
				return result.Status
			case "not_a_job_page":
				return "insufficient_content"
			case "request_failed":
				return "fetch_failed"
			default:
				return ""
			}
		},
		DiagnoseAttempt: diagnoseJobAttempt,
		FetchFailure: func(result Result, document Document, err error) Result {
			if document.Strategy == "direct_http" {
				result.HTTPStatus = document.StatusCode
				result.ResponseSizeBytes = document.SizeBytes
			} else if strings.HasPrefix(document.Strategy, "jina_") {
				result.FallbackHTTPStatus = document.StatusCode
				result.FallbackResponseSizeBytes = document.SizeBytes
			}
			switch document.StatusCode {
			case http.StatusUnauthorized:
				result.Status = "login_required"
			case http.StatusForbidden, http.StatusProxyAuthRequired, http.StatusTooManyRequests:
				result.Status = "blocked"
			}
			if result.Error == "" {
				result.Error = err.Error()
			}
			return result
		},
		OnDocument: func(document Document) {
			if document.Strategy == "direct_http" {
				originalHTML = string(document.Raw)
			}
			if observer.OnDocument != nil {
				observer.OnDocument(document)
			}
		},
		OnAttempt: func(document Document, attempt Attempt, extracted Result, assessment QualityAssessment) {
			if observer.OnAttempt != nil {
				observer.OnAttempt(document, attempt, extracted, assessment)
			}
		},
	}
	outcome, err := engine.Run(ctx, rawURL, initial)
	result := outcome.Data
	if err != nil {
		result.Error = err.Error()
		result.ContextError = err
	}
	result.Attempts = outcome.Attempts
	result.SelectedFetcher = outcome.SelectedFetcher
	result.Quality = jobQualityValidator{}.Validate(result)
	result.QualityScore = result.Quality.Score
	result.TotalElapsedMS = time.Since(started).Milliseconds()
	result.ElapsedMS = result.TotalElapsedMS
	result.HTTPElapsedMS = result.TotalElapsedMS
	if len(outcome.Attempts) > 0 {
		result.FetchMethod = outcome.Attempts[0].Fetcher
		result.FallbackUsed = len(outcome.Attempts) > 1
		if result.FallbackUsed {
			if strings.HasPrefix(result.FetchMethod, "direct_http") &&
				strings.HasPrefix(outcome.Attempts[1].Fetcher, "jina_") {
				result.FetchMethod = "http+jina"
			} else {
				result.FetchMethod += "+fallback"
			}
		}
		for _, attempt := range outcome.Attempts {
			if attempt.Fetcher == "direct_http" {
				result.HTTPElapsedMS = attempt.ElapsedMS
				break
			}
		}
	}
	if result.FallbackUsed {
		result.FallbackReason = "previous extraction did not meet quality requirements"
		for _, attempt := range outcome.Attempts[1:] {
			if strings.HasPrefix(attempt.Fetcher, "jina_") {
				result.FallbackElapsedMS += attempt.ElapsedMS
				result.FallbackHTTPStatus = attempt.HTTPStatus
				result.FallbackResponseSizeBytes = attempt.ResponseSizeBytes
				if attempt.Error != "" {
					result.FallbackError = appendError(result.FallbackError, attempt.Error)
				}
			}
		}
	}
	result.Diagnostics.MissingFields = missingJobFields(result.Job)
	if result.Error == "" && !result.Quality.Sufficient {
		for index := len(result.Attempts) - 1; index >= 0; index-- {
			if result.Attempts[index].Error != "" {
				result.Error = result.Attempts[index].Error
				break
			}
		}
	}
	if result.Quality.Sufficient {
		result.Status = "success"
		for _, attempt := range result.Attempts {
			if attempt.Fetcher == result.SelectedFetcher {
				result.Diagnostics = attempt.Diagnostics
			}
		}
		result.Diagnostics.MissingFields = missingJobFields(result.Job)
		result.BrowserRequired = false
		result.Confidence = ""
		result.Reasons = nil
		result.Error = ""
		result.FallbackError = ""
		result.Diagnostics.PossibleJSRequired = false
		result.Diagnostics.RejectedFields = nil
	} else if result.Status == "blocked" || result.Status == "login_required" || result.Status == "ambiguous" {
		result.BrowserRequired = false
	} else if hasRelevantJobFields(result.Job) {
		result.Status = "partial"
	} else if len(result.Attempts) > 0 {
		if len(result.Attempts) == 1 && result.Attempts[0].Status == "javascript_required" {
			result.Status = "javascript_required"
			return result, originalHTML
		}
		allFetchesFailed := true
		for _, attempt := range result.Attempts {
			if attempt.Status != "fetch_failed" && attempt.Status != "http_error" {
				allFetchesFailed = false
				break
			}
		}
		if allFetchesFailed {
			result.Status = "fetch_failed"
		} else {
			result.Status = "extraction_failed"
		}
	}
	return result, originalHTML
}

func initialResult(rawURL string) Result {
	parsedURL, _ := url.Parse(rawURL)
	source := ""
	if parsedURL != nil {
		source = parsedURL.Hostname()
	}
	result := Result{
		Status:            "request_failed",
		Source:            source,
		ExtractionMethods: []string{},
		FieldSources:      make(map[string]string),
		Job:               Job{SourceURL: rawURL, ExternalIDs: identifiersFromURL(rawURL)},
		Diagnostics: Diagnostics{
			MissingFields: missingJobFields(Job{}),
		},
	}
	result.FieldSources["source_url"] = "input"
	if len(result.Job.ExternalIDs) > 0 {
		result.Job.ExternalID = result.Job.ExternalIDs[0]
		result.FieldSources["external_id"] = "url"
		result.FieldSources["external_ids"] = "url"
	}
	return result
}

func extractHTTPDocument(rawURL string, fetched FetchResult) (Result, string) {
	result := initialResult(rawURL)
	result.HTTPStatus = fetched.StatusCode
	result.ElapsedMS = fetched.Elapsed.Milliseconds()
	result.ResponseSizeBytes = fetched.SizeBytes

	bodyLower := strings.ToLower(fetched.HTML)
	result.Diagnostics.LoginRequired = looksLikeLoginPage(bodyLower, fetched.FinalURL)
	doc, parseErr := goquery.NewDocumentFromReader(strings.NewReader(fetched.HTML))
	blockedScreen := false
	if parseErr == nil {
		result.Diagnostics.CaptchaDetected = detectCaptcha(doc)
		blocked, login := detectRemoteRestriction(doc.Find("title, h1").Text())
		blockedScreen = blocked
		result.Diagnostics.LoginRequired = result.Diagnostics.LoginRequired || login
	}
	if fetched.StatusCode == http.StatusUnauthorized {
		result.Status = "login_required"
		result.Error = "HTTP 401 Unauthorized"
		return result, fetched.HTML
	}
	if fetched.StatusCode == http.StatusForbidden || fetched.StatusCode == http.StatusProxyAuthRequired ||
		fetched.StatusCode == http.StatusTooManyRequests {
		result.Status = "blocked"
		result.Error = fmt.Sprintf("HTTP %d %s", fetched.StatusCode, http.StatusText(fetched.StatusCode))
		return result, fetched.HTML
	}

	if fetched.StatusCode >= http.StatusMultipleChoices {
		result.Error = fmt.Sprintf("HTTP %d %s", fetched.StatusCode, http.StatusText(fetched.StatusCode))
		return result, fetched.HTML
	}

	if parseErr != nil {
		result.Status = "extraction_failed"
		result.Error = fmt.Sprintf("parse HTML: %v", parseErr)
		return result, fetched.HTML
	}

	jsonLDJobs, jsonLDFound, jsonLDLimitations := extractJSONLD(doc)
	hydrationJobs, hydrationFound, hydrationLimitations := extractHydration(doc)
	result.Diagnostics.ExecutedExtractors = []string{"json_ld", "hydration"}
	metadataJob := Job{}
	htmlJob := Job{}
	if !result.Diagnostics.LoginRequired {
		metadataJob = extractMetadata(doc)
		htmlJob = extractHTML(doc)
		result.Diagnostics.ExecutedExtractors = append(result.Diagnostics.ExecutedExtractors, "metadata", "html")
	}
	jobEvidence := hasSemanticJobEvidence(doc, fetched.FinalURL, jsonLDJobs, hydrationJobs)
	result.SemanticEvidence = jobEvidence
	result.Diagnostics.JSONLDFound = jsonLDFound
	result.Diagnostics.HydrationDataFound = hydrationFound
	result.Diagnostics.Limitations = append(jsonLDLimitations, hydrationLimitations...)

	bestJSONLD, ambiguous := selectJSONLDJob(jsonLDJobs, rawURL)
	if ambiguous && !result.Diagnostics.LoginRequired && !result.Diagnostics.CaptchaDetected && !blockedScreen {
		result.Status = "ambiguous"
		return result, fetched.HTML
	}
	bestHydration := bestJob(hydrationJobs)
	if conflictingJobTitles(bestJSONLD, bestHydration) {
		bestHydration = Job{}
	}
	for _, strategy := range []struct {
		name string
		job  Job
	}{
		{"json_ld", bestJSONLD},
		{"hydration", bestHydration},
		{"metadata", metadataJob},
		{"html", htmlJob},
	} {
		if mergeJob(&result.Job, strategy.job, strategy.name, result.FieldSources) {
			result.ExtractionMethods = append(result.ExtractionMethods, strategy.name)
		}
	}
	unvalidatedTitle := result.Job.Title
	unvalidatedDescription := result.Job.Description
	result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields,
		validateJobSemantics(&result.Job, result.FieldSources, jobEvidence)...)
	if unvalidatedTitle != "" && result.Job.Title == "" {
		result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields, "title")
	}
	if unvalidatedDescription != "" && result.Job.Description == "" {
		result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields, "description")
	}
	result.ExtractionMethods = pruneExtractionMethods(result.ExtractionMethods, result.FieldSources)
	result.Diagnostics.MissingFields = missingJobFields(result.Job)

	if result.Diagnostics.LoginRequired {
		result.Status = "login_required"
		return result, fetched.HTML
	}
	if result.Diagnostics.CaptchaDetected || blockedScreen {
		result.Status = "blocked"
		return result, fetched.HTML
	}

	hasExtractedData := hasJobData(result.Job)
	csr := assessClientSideRendering(doc, result.Job, hasValidStructuredJob(jsonLDJobs), hasValidStructuredJob(hydrationJobs))
	if csr.required {
		result.Status = "javascript_required"
		result.Confidence = csr.confidence
		result.Reasons = csr.reasons
		result.BrowserRequired = true
		result.Diagnostics.PossibleJSRequired = true
		return result, fetched.HTML
	}
	switch {
	case hasExtractedData && jobEvidence:
		result.Status = "partial"
	default:
		result.Status = "insufficient_content"
	}
	return result, fetched.HTML
}

type jobDocumentExtractor struct{}

func (jobDocumentExtractor) Supports(document Document) bool {
	return document.Format == FormatHTML || document.Format == FormatMarkdown || document.Format == FormatText
}

func (jobDocumentExtractor) Extract(ctx context.Context, document Document) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if document.Strategy == "direct_http" && (document.Format == FormatHTML || document.StatusCode >= http.StatusMultipleChoices) {
		result, _ := extractHTTPDocument(document.OriginalURL, FetchResult{
			HTML:        string(document.Raw),
			StatusCode:  document.StatusCode,
			SizeBytes:   document.SizeBytes,
			Elapsed:     document.Elapsed,
			FinalURL:    document.FinalURL,
			ContentType: document.ContentType,
		})
		return result, nil
	}

	result := initialResult(document.OriginalURL)
	result.FallbackHTTPStatus = document.StatusCode
	result.FallbackResponseSizeBytes = document.SizeBytes
	var job Job
	var sources map[string]string
	var inferred []string
	var evidence, ambiguous bool
	switch document.Format {
	case FormatMarkdown:
		result.Diagnostics.ExecutedExtractors = []string{document.Strategy}
		job, sources, inferred = extractMarkdownJob(string(document.Raw), document.OriginalURL)
		evidence = hasSemanticMarkdownJob(job)
	case FormatHTML:
		result.Diagnostics.ExecutedExtractors = []string{"json_ld", "hydration", "metadata", "html"}
		job, sources, evidence, ambiguous = extractHTMLFallback(string(document.Raw), document.OriginalURL, document.Strategy)
	case FormatText:
		result.Diagnostics.ExecutedExtractors = []string{document.Strategy}
		job, sources, evidence = extractPlainTextJob(string(document.Raw), document.OriginalURL)
	}
	blocked, loginRequired := detectRemoteRestriction(string(document.Raw))
	if blocked {
		result.Status = "blocked"
		result.Diagnostics.CaptchaDetected = true
		result.Diagnostics.MissingFields = missingJobFields(job)
		return result, nil
	}
	if loginRequired {
		result.Status = "login_required"
		result.Diagnostics.LoginRequired = true
		result.Diagnostics.MissingFields = missingJobFields(job)
		return result, nil
	}
	if ambiguous {
		result.Status = "ambiguous"
		return result, nil
	}
	result.Job = job
	result.FieldSources = sources
	if result.FieldSources == nil {
		result.FieldSources = make(map[string]string)
	}
	result.FieldSources["source_url"] = "input"
	result.ExtractionMethods = []string{document.Strategy}
	result.InferredFields = inferred
	result.SemanticEvidence = evidence
	unvalidatedTitle := result.Job.Title
	unvalidatedDescription := result.Job.Description
	result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields,
		validateJobSemantics(&result.Job, result.FieldSources, evidence)...)
	if unvalidatedTitle != "" && result.Job.Title == "" {
		result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields, "title")
	}
	if unvalidatedDescription != "" && result.Job.Description == "" {
		result.Diagnostics.RejectedFields = appendUnique(result.Diagnostics.RejectedFields, "description")
	}
	result.Diagnostics.MissingFields = missingJobFields(result.Job)
	if evidence {
		result.Status = "partial"
	} else {
		result.Status = "insufficient_content"
	}
	return result, nil
}

func detectRemoteRestriction(content string) (bool, bool) {
	text := strings.ToLower(strings.Join(strings.Fields(content), " "))
	blocked := containsAny(text,
		"verify you are human", "complete the captcha", "captcha challenge",
		"please verify that you are not a robot", "access denied", "403 forbidden",
		"request blocked by",
	)
	login := containsAny(text, "login required", "sign in to continue", "log in to continue", "authentication required")
	return blocked, login
}

type jobQualityValidator struct{}

func (jobQualityValidator) Validate(result Result) QualityAssessment {
	assessment := QualityAssessment{MissingFields: missingJobFields(result.Job)}
	addEvidence := func(ok bool, label string, points int) {
		if ok {
			assessment.Score += points
			assessment.Evidence = append(assessment.Evidence, label)
		}
	}
	title := strings.TrimSpace(result.Job.Title)
	description := strings.TrimSpace(result.Job.Description)
	relevantDescription := isRelevantJobDescription(description, result.FieldSources["description"])
	coherent := result.Job.Company == "" ||
		!strings.EqualFold(strings.TrimSpace(result.Job.Company), title)
	specificTitle := isSpecificJobTitle(title, result.Job.Company)
	addEvidence(specificTitle, "specific title", 25)
	addEvidence(relevantDescription, "relevant description", 35)
	addEvidence(strings.TrimSpace(result.Job.Company) != "" && !isPlaceholder(result.Job.Company), "company", 15)
	validRequirements := hasValidJobItems(result.Job.Requirements)
	validResponsibilities := hasValidJobItems(result.Job.Responsibilities)
	addEvidence(validRequirements, "requirements", 8)
	addEvidence(validResponsibilities, "responsibilities", 8)
	addEvidence(strings.TrimSpace(result.Job.Location) != "" && !isPlaceholder(result.Job.Location), "location", 4)
	addEvidence(strings.TrimSpace(result.Job.WorkplaceType) != "" && !isPlaceholder(result.Job.WorkplaceType), "workplace type", 3)
	addEvidence(strings.TrimSpace(result.Job.Seniority) != "" && !isPlaceholder(result.Job.Seniority), "seniority", 3)
	if validFieldSourceCount(result) > 1 {
		assessment.Score++
		assessment.Evidence = append(assessment.Evidence, "field provenance")
	}
	addEvidence(coherent && specificTitle && relevantDescription, "field coherence", 1)

	if !specificTitle {
		assessment.MissingFields = appendUnique(assessment.MissingFields, "title")
		assessment.RejectionReasons = append(assessment.RejectionReasons, "job-specific title is missing")
	}
	if !relevantDescription {
		assessment.MissingFields = appendUnique(assessment.MissingFields, "description")
		assessment.RejectionReasons = append(assessment.RejectionReasons, "relevant job description is missing or institutional")
	}
	if !result.SemanticEvidence {
		assessment.RejectionReasons = append(assessment.RejectionReasons, "no job-specific semantic evidence found")
	}
	if !coherent {
		assessment.RejectionReasons = append(assessment.RejectionReasons, "title and company fields conflict")
	}
	accessAllowed := result.Status != "blocked" && result.Status != "login_required" && result.Status != "ambiguous" &&
		!result.Diagnostics.CaptchaDetected && !result.Diagnostics.LoginRequired
	if !accessAllowed {
		assessment.RejectionReasons = append(assessment.RejectionReasons, "access restrictions prevent accepting this result")
	}
	assessment.Sufficient = specificTitle && relevantDescription && assessment.Score >= 60 &&
		result.SemanticEvidence && coherent && accessAllowed
	return assessment
}

type jobResultNormalizer struct{}

func (jobResultNormalizer) Merge(current, next Result) Result {
	if current.FieldSources == nil {
		current.FieldSources = make(map[string]string)
	}
	titleConflict := next.Job.Title != "" && current.Job.Title != "" &&
		!strings.EqualFold(strings.TrimSpace(current.Job.Title), strings.TrimSpace(next.Job.Title))
	replaceTitle := false
	if titleConflict {
		currentTitleSpecific := isSpecificJobTitle(current.Job.Title, current.Job.Company)
		nextTitleSpecific := isSpecificJobTitle(next.Job.Title, next.Job.Company)
		if currentTitleSpecific || !nextTitleSpecific {
			current.Diagnostics.Limitations = append(current.Diagnostics.Limitations, "conflicting job titles across fetch strategies; later fields were not merged")
			return current
		}
		replaceTitle = true
	}
	companyConflict := next.Job.Company != "" && current.Job.Company != "" &&
		!strings.EqualFold(strings.TrimSpace(current.Job.Company), strings.TrimSpace(next.Job.Company))
	replaceCompany := false
	if companyConflict {
		if sourceTrust(next.FieldSources["company"]) <= sourceTrust(current.FieldSources["company"]) {
			current.Diagnostics.Limitations = append(current.Diagnostics.Limitations, "conflicting company fields across fetch strategies; later fields were not merged")
			return current
		}
		replaceCompany = true
	}
	if replaceTitle {
		current.Job.Title = next.Job.Title
		current.FieldSources["title"] = next.FieldSources["title"]
		current.Diagnostics.Limitations = append(current.Diagnostics.Limitations, "generic title replaced by a more specific title from a later strategy")
	}
	if replaceCompany {
		current.Job.Company = next.Job.Company
		current.FieldSources["company"] = next.FieldSources["company"]
		current.Diagnostics.Limitations = append(current.Diagnostics.Limitations, "company conflict resolved in favor of the higher-trust source")
	}
	before := current.Job
	mergeJobByTrust(&current.Job, next.Job, next.FieldSources, current.FieldSources)
	copyFallbackSources(before, next.Job, next.FieldSources, current.FieldSources)
	current.ExtractionMethods = appendUnique(current.ExtractionMethods, next.ExtractionMethods...)
	current.InferredFields = mergeInferredFields(current.InferredFields, next.InferredFields, before, next.Job)
	current.Diagnostics.JSONLDFound = current.Diagnostics.JSONLDFound || next.Diagnostics.JSONLDFound
	current.Diagnostics.HydrationDataFound = current.Diagnostics.HydrationDataFound || next.Diagnostics.HydrationDataFound
	current.Diagnostics.CaptchaDetected = current.Diagnostics.CaptchaDetected || next.Diagnostics.CaptchaDetected
	current.Diagnostics.LoginRequired = current.Diagnostics.LoginRequired || next.Diagnostics.LoginRequired
	current.Diagnostics.PossibleJSRequired = current.Diagnostics.PossibleJSRequired || next.Diagnostics.PossibleJSRequired
	current.Diagnostics.RejectedFields = appendUnique(current.Diagnostics.RejectedFields, next.Diagnostics.RejectedFields...)
	current.SemanticEvidence = current.SemanticEvidence || next.SemanticEvidence
	current.Diagnostics.Limitations = appendUnique(current.Diagnostics.Limitations, next.Diagnostics.Limitations...)
	if current.HTTPStatus == 0 {
		current.HTTPStatus = next.HTTPStatus
		current.ResponseSizeBytes = next.ResponseSizeBytes
	}
	if next.FallbackHTTPStatus != 0 {
		current.FallbackHTTPStatus = next.FallbackHTTPStatus
		current.FallbackResponseSizeBytes = next.FallbackResponseSizeBytes
	}
	if next.Status == "blocked" || next.Status == "login_required" || next.Status == "ambiguous" {
		current.Status = next.Status
		current.Error = next.Error
	} else if current.Status == "" || current.Status == "request_failed" || current.Status == "not_a_job_page" {
		current.Status = next.Status
	}
	if next.BrowserRequired && current.Status != "success" {
		current.BrowserRequired = true
		current.Confidence = next.Confidence
		current.Reasons = appendUnique(current.Reasons, next.Reasons...)
	}
	current.Diagnostics.MissingFields = missingJobFields(current.Job)
	current.ExtractionMethods = pruneExtractionMethods(current.ExtractionMethods, current.FieldSources)
	return current
}

func isSpecificJobTitle(title, company string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	if title == "" || isPlaceholder(title) ||
		strings.EqualFold(strings.TrimSpace(title), strings.TrimSpace(company)) {
		return false
	}
	switch strings.Trim(title, " -|:") {
	case "welcome", "home", "homepage", "jobs", "careers", "career",
		"positions", "vacancies", "opportunities", "job opening", "open roles":
		return false
	}
	if len(strings.Fields(title)) == 1 && !isLikelyJobTitle(title) {
		return false
	}
	return !containsAny(title,
		"careers", "career opportunities", "career page", "open positions",
		"available roles", "job opportunities", "job listings", "career site",
		"vacancies", "positions", "vagas abertas", "trabalhe conosco",
		"join our team", "welcome to",
	)
}

func hasValidStructuredJob(jobs []Job) bool {
	for _, job := range jobs {
		if isSpecificJobTitle(job.Title, job.Company) &&
			isRelevantJobDescription(job.Description, "structured") {
			return true
		}
	}
	return false
}

func hasRelevantJobFields(job Job) bool {
	return strings.TrimSpace(job.Title) != "" ||
		strings.TrimSpace(job.Company) != "" ||
		strings.TrimSpace(job.Description) != "" ||
		strings.TrimSpace(job.Location) != "" ||
		strings.TrimSpace(job.WorkplaceType) != "" ||
		strings.TrimSpace(job.EmploymentType) != "" ||
		strings.TrimSpace(job.Seniority) != "" ||
		len(job.Requirements) > 0 || len(job.Responsibilities) > 0 ||
		len(job.Benefits) > 0 || job.SalaryMin != nil || job.SalaryMax != nil
}

func hasValidJobItems(items []string) bool {
	valid, _ := filterValidJobItems(items)
	return len(valid) > 0
}

func validFieldSourceCount(result Result) int {
	job := result.Job
	count := 0
	for _, present := range []bool{
		isSpecificJobTitle(job.Title, job.Company),
		!isPlaceholder(job.Company),
		isRelevantJobDescription(job.Description, result.FieldSources["description"]),
		!isPlaceholder(job.Location),
		!isPlaceholder(job.WorkplaceType),
		!isPlaceholder(job.EmploymentType),
		!isPlaceholder(job.Seniority),
		hasValidJobItems(job.Requirements),
		hasValidJobItems(job.Responsibilities),
		hasValidJobItems(job.Benefits),
	} {
		if present {
			count++
		}
	}
	return count
}

func diagnoseJobAttempt(result Result, assessment QualityAssessment) AttemptDiagnostics {
	methods := append([]string(nil), result.Diagnostics.ExecutedExtractors...)
	if len(methods) == 0 {
		methods = append([]string(nil), result.ExtractionMethods...)
	}
	details := AttemptDiagnostics{
		ExtractionMethods:     methods,
		MissingRequiredFields: make([]string, 0, 2),
		ValidationResult:      "insufficient_content",
		Diagnostics:           result.Diagnostics,
		Reasons:               append([]string(nil), result.Reasons...),
		BrowserRequired:       result.BrowserRequired,
	}
	addField := func(name string, present, valid bool) {
		if valid {
			details.ValidFields = append(details.ValidFields, name)
		} else if present {
			details.RejectedFields = append(details.RejectedFields, name)
		}
	}
	titleValid := isSpecificJobTitle(result.Job.Title, result.Job.Company)
	descriptionValid := isRelevantJobDescription(result.Job.Description, result.FieldSources["description"])
	addField("title", strings.TrimSpace(result.Job.Title) != "", titleValid)
	addField("description", strings.TrimSpace(result.Job.Description) != "", descriptionValid)
	for _, field := range []struct {
		name    string
		present bool
		valid   bool
	}{
		{"company", strings.TrimSpace(result.Job.Company) != "", !isPlaceholder(result.Job.Company)},
		{"location", strings.TrimSpace(result.Job.Location) != "", !isPlaceholder(result.Job.Location)},
		{"workplace_type", strings.TrimSpace(result.Job.WorkplaceType) != "", !isPlaceholder(result.Job.WorkplaceType)},
		{"employment_type", strings.TrimSpace(result.Job.EmploymentType) != "", !isPlaceholder(result.Job.EmploymentType)},
		{"seniority", strings.TrimSpace(result.Job.Seniority) != "", !isPlaceholder(result.Job.Seniority)},
		{"requirements", len(result.Job.Requirements) > 0, hasValidJobItems(result.Job.Requirements)},
		{"responsibilities", len(result.Job.Responsibilities) > 0, hasValidJobItems(result.Job.Responsibilities)},
		{"benefits", len(result.Job.Benefits) > 0, hasValidJobItems(result.Job.Benefits)},
	} {
		if field.valid {
			details.ValidFields = append(details.ValidFields, field.name)
		} else if field.present {
			details.RejectedFields = append(details.RejectedFields, field.name)
		}
	}
	if !titleValid {
		details.MissingRequiredFields = append(details.MissingRequiredFields, "title")
	}
	if !descriptionValid {
		details.MissingRequiredFields = append(details.MissingRequiredFields, "description")
	}
	if assessment.Sufficient {
		details.ValidationResult = "success"
		return details
	}
	if result.Status == "request_failed" {
		details.ValidationResult = "fetch_failed"
		details.FallbackReason = "Document fetch did not produce an extractable response"
	} else if result.Status == "javascript_required" {
		details.ValidationResult = "javascript_required"
	} else if titleValid || descriptionValid || hasRelevantJobFields(result.Job) {
		details.ValidationResult = "partial"
	}
	details.RejectedFields = append(details.RejectedFields, result.Diagnostics.RejectedFields...)
	if details.FallbackReason != "" {
		return details
	}
	if len(details.ValidFields) == 0 {
		details.FallbackReason = "No relevant job content extracted"
	} else {
		details.FallbackReason = "Required job title or description is missing or invalid"
	}
	return details
}

func appendUnique(existing []string, added ...string) []string {
	seen := make(map[string]bool, len(existing)+len(added))
	for _, value := range existing {
		seen[value] = true
	}
	for _, value := range added {
		if value != "" && !seen[value] {
			existing = append(existing, value)
			seen[value] = true
		}
	}
	return existing
}

func mergeJobByTrust(target *Job, source Job, sourceNames, currentSources map[string]string) {
	for _, field := range []struct {
		name string
		get  func(Job) string
		set  func(*Job, string)
	}{
		{"title", func(j Job) string { return j.Title }, func(j *Job, v string) { j.Title = v }},
		{"company", func(j Job) string { return j.Company }, func(j *Job, v string) { j.Company = v }},
		{"description", func(j Job) string { return j.Description }, func(j *Job, v string) { j.Description = v }},
		{"location", func(j Job) string { return j.Location }, func(j *Job, v string) { j.Location = v }},
		{"workplace_type", func(j Job) string { return j.WorkplaceType }, func(j *Job, v string) { j.WorkplaceType = v }},
		{"employment_type", func(j Job) string { return j.EmploymentType }, func(j *Job, v string) { j.EmploymentType = v }},
		{"seniority", func(j Job) string { return j.Seniority }, func(j *Job, v string) { j.Seniority = v }},
		{"currency", func(j Job) string { return j.Currency }, func(j *Job, v string) { j.Currency = v }},
		{"published_at", func(j Job) string { return j.PublishedAt }, func(j *Job, v string) { j.PublishedAt = v }},
		{"expires_at", func(j Job) string { return j.ExpiresAt }, func(j *Job, v string) { j.ExpiresAt = v }},
		{"external_id", func(j Job) string { return j.ExternalID }, func(j *Job, v string) { j.ExternalID = v }},
	} {
		value := field.get(source)
		if value != "" && (field.get(*target) == "" ||
			sourceTrust(sourceNames[field.name]) > sourceTrust(currentSources[field.name])) {
			field.set(target, strings.TrimSpace(value))
			currentSources[field.name] = sourceNames[field.name]
		}
		target.ExternalIDs = appendUnique(target.ExternalIDs, source.ExternalIDs...)
		if len(source.ExternalIDs) > 0 && currentSources["external_ids"] == "" {
			currentSources["external_ids"] = sourceNames["external_ids"]
		} else if len(source.ExternalIDs) > 0 && sourceNames["external_ids"] != "" &&
			!strings.Contains(currentSources["external_ids"], sourceNames["external_ids"]) {
			currentSources["external_ids"] += "+" + sourceNames["external_ids"]
		}
	}
	if target.SalaryMin == nil && source.SalaryMin != nil {
		value := *source.SalaryMin
		target.SalaryMin = &value
		currentSources["salary_min"] = sourceNames["salary_min"]
	}
	if target.SalaryMax == nil && source.SalaryMax != nil {
		value := *source.SalaryMax
		target.SalaryMax = &value
		currentSources["salary_max"] = sourceNames["salary_max"]
	}
	for _, list := range []struct {
		name string
		get  func(Job) []string
		set  func(*Job, []string)
	}{
		{"requirements", func(j Job) []string { return j.Requirements }, func(j *Job, v []string) { j.Requirements = v }},
		{"differentials", func(j Job) []string { return j.Differentials }, func(j *Job, v []string) { j.Differentials = v }},
		{"responsibilities", func(j Job) []string { return j.Responsibilities }, func(j *Job, v []string) { j.Responsibilities = v }},
		{"benefits", func(j Job) []string { return j.Benefits }, func(j *Job, v []string) { j.Benefits = v }},
	} {
		values := append(append([]string(nil), list.get(*target)...), list.get(source)...)
		values = uniqueStrings(values)
		if len(values) > 0 {
			list.set(target, values)
			if currentSources[list.name] == "" {
				currentSources[list.name] = sourceNames[list.name]
			} else if sourceNames[list.name] != "" && sourceNames[list.name] != currentSources[list.name] {
				currentSources[list.name] = currentSources[list.name] + "+" + sourceNames[list.name]
			}
		}
	}
}

func sourceTrust(source string) int {
	if parts := strings.Split(source, "+"); len(parts) > 1 {
		trust := 0
		for _, part := range parts {
			if candidate := sourceTrust(part); candidate > trust {
				trust = candidate
			}
		}
		return trust
	}
	switch source {
	case "json_ld":
		return 100
	case "hydration":
		return 90
	case "jina_markdown":
		return 80
	case "html", "jina_html":
		return 70
	case "metadata":
		return 50
	case "jina_text":
		return 40
	case "inferred", "url":
		return 20
	default:
		return 75
	}
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			result = append(result, value)
			seen[value] = true
		}
	}
	return result
}

func extractPlainTextJob(content, sourceURL string) (Job, map[string]string, bool) {
	lines := strings.Split(content, "\n")
	var cleaned []string
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimLeft(line, "•-* \t"))
		if line != "" && !isIrrelevantMarkdownText(line) {
			cleaned = append(cleaned, line)
		}
	}
	job := Job{SourceURL: sourceURL, ExternalIDs: identifiersFromURL(sourceURL)}
	sources := map[string]string{}
	if len(job.ExternalIDs) > 0 {
		job.ExternalID = job.ExternalIDs[0]
		sources["external_id"] = "url"
		sources["external_ids"] = "url"
	}
	var description []string
	var section string
	for _, line := range cleaned {
		lower := strings.ToLower(line)
		if value, ok := markdownLabelValue(line, "job title", "position", "role", "cargo", "título da vaga", "titulo da vaga"); ok {
			job.Title = value
			sources["title"] = "jina_text"
			continue
		} else if value, ok := markdownLabelValue(line, "company", "employer", "empresa"); ok {
			job.Company = value
			sources["company"] = "jina_text"
			continue
		} else if value, ok := markdownLabelValue(line, "location", "localização", "localizacao"); ok {
			job.Location = value
			sources["location"] = "jina_text"
			continue
		} else if value, ok := markdownLabelValue(line, "description", "job description", "descrição", "descrição da vaga"); ok {
			description = append(description, value)
			sources["description"] = "jina_text"
			continue
		}
		kind := markdownSectionKind(line)
		if kind != "other" {
			section = kind
			continue
		}
		switch section {
		case "requirements":
			job.Requirements = append(job.Requirements, line)
		case "responsibilities":
			job.Responsibilities = append(job.Responsibilities, line)
		case "benefits":
			job.Benefits = append(job.Benefits, line)
		case "description":
			description = append(description, line)
		default:
			if hasJobDescriptionLanguage(lower) && !hasInstitutionalIntroduction(line) {
				description = append(description, line)
			}
		}
	}
	if job.Title == "" && len(cleaned) > 0 && isLikelyJobTitle(cleaned[0]) {
		job.Title = cleaned[0]
		sources["title"] = "jina_text"
	}
	if len(description) > 0 {
		job.Description = strings.Join(description, "\n\n")
		sources["description"] = "jina_text"
	}
	if len(job.Requirements) > 0 {
		sources["requirements"] = "jina_text"
	}
	if len(job.Responsibilities) > 0 {
		sources["responsibilities"] = "jina_text"
	}
	return job, sources, hasSemanticMarkdownJob(job)
}

func extractHTMLFallback(markup, sourceURL string, sourceStrategy ...string) (Job, map[string]string, bool, bool) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup))
	if err != nil {
		return Job{}, nil, false, false
	}
	method := "jina_html"
	if len(sourceStrategy) > 0 && sourceStrategy[0] != "" {
		method = sourceStrategy[0]
	}
	var job Job
	sources := make(map[string]string)
	jsonLDJobs, _, _ := extractJSONLD(doc)
	hydrationJobs, _, _ := extractHydration(doc)
	primary, ambiguous := selectJSONLDJob(jsonLDJobs, sourceURL)
	if ambiguous {
		return Job{}, nil, false, true
	}
	mergeJob(&job, primary, method, sources)
	if hydrated := bestJob(hydrationJobs); !conflictingJobTitles(primary, hydrated) {
		mergeJob(&job, hydrated, method, sources)
	}
	mergeJob(&job, extractMetadata(doc), method, sources)
	mergeJob(&job, extractHTML(doc), method, sources)
	evidence := hasSemanticJobEvidence(doc, sourceURL, jsonLDJobs, hydrationJobs)
	validateJobSemantics(&job, sources, evidence)
	job.SourceURL = ""
	return job, sources, evidence, false
}

func hasSemanticMarkdownJob(job Job) bool {
	return strings.TrimSpace(job.Title) != "" &&
		(job.Description != "" || len(job.Responsibilities) > 0 || len(job.Requirements) > 0)
}

func copyFallbackSources(before, fallback Job, fallbackSources, sources map[string]string) {
	for _, field := range []struct {
		name   string
		before string
		value  string
	}{
		{"title", before.Title, fallback.Title},
		{"company", before.Company, fallback.Company},
		{"description", before.Description, fallback.Description},
		{"location", before.Location, fallback.Location},
		{"workplace_type", before.WorkplaceType, fallback.WorkplaceType},
		{"employment_type", before.EmploymentType, fallback.EmploymentType},
		{"seniority", before.Seniority, fallback.Seniority},
		{"currency", before.Currency, fallback.Currency},
		{"published_at", before.PublishedAt, fallback.PublishedAt},
		{"expires_at", before.ExpiresAt, fallback.ExpiresAt},
		{"external_id", before.ExternalID, fallback.ExternalID},
		{"external_ids", strings.Join(before.ExternalIDs, "\x00"), strings.Join(fallback.ExternalIDs, "\x00")},
		{"requirements", strings.Join(before.Requirements, "\x00"), strings.Join(fallback.Requirements, "\x00")},
		{"differentials", strings.Join(before.Differentials, "\x00"), strings.Join(fallback.Differentials, "\x00")},
		{"responsibilities", strings.Join(before.Responsibilities, "\x00"), strings.Join(fallback.Responsibilities, "\x00")},
		{"benefits", strings.Join(before.Benefits, "\x00"), strings.Join(fallback.Benefits, "\x00")},
	} {
		if field.before == "" && field.value != "" && fallbackSources[field.name] != "" {
			sources[field.name] = fallbackSources[field.name]
		}
	}
	if before.SalaryMin == nil && fallback.SalaryMin != nil && fallbackSources["salary_min"] != "" {
		sources["salary_min"] = fallbackSources["salary_min"]
	}
	if before.SalaryMax == nil && fallback.SalaryMax != nil && fallbackSources["salary_max"] != "" {
		sources["salary_max"] = fallbackSources["salary_max"]
	}
}

func mergeInferredFields(existing, added []string, before, after Job) []string {
	for _, field := range added {
		if field == "seniority" && before.Seniority == "" && after.Seniority != "" {
			existing = append(existing, field)
		}
	}
	return existing
}

func detectCaptcha(doc *goquery.Document) bool {
	if doc.Find(`[class*="captcha"], [id*="captcha"], iframe[src*="recaptcha"], iframe[src*="hcaptcha"], [name="g-recaptcha-response"], [name="h-captcha-response"]`).Length() > 0 {
		return true
	}
	text := strings.ToLower(strings.Join(strings.Fields(doc.Find("body").Text()), " "))
	return containsAny(text,
		"verify you are human", "complete the captcha", "captcha challenge",
		"prove you are human", "please verify that you are not a robot",
	)
}

func conflictingJobTitles(a, b Job) bool {
	return isSpecificJobTitle(a.Title, a.Company) && isSpecificJobTitle(b.Title, b.Company) &&
		normalizeForCompare(a.Title) != normalizeForCompare(b.Title)
}

func selectJSONLDJob(jobs []Job, sourceURL string) (Job, bool) {
	if len(jobs) <= 1 {
		return bestJob(jobs), false
	}
	var matching, viable []Job
	ids := identifiersFromURL(sourceURL)
	for _, job := range jobs {
		if !isSpecificJobTitle(job.Title, job.Company) {
			continue
		}
		viable = append(viable, job)
		for _, id := range ids {
			if slices.Contains(job.ExternalIDs, id) {
				matching = append(matching, job)
				break
			}
		}
	}
	if len(matching) > 0 {
		viable = matching
	}
	if len(viable) > 1 {
		for _, other := range viable[1:] {
			if conflictingJobTitles(viable[0], other) ||
				normalizeForCompare(viable[0].Description) != normalizeForCompare(other.Description) {
				return Job{}, true
			}
		}
	}
	return bestJob(viable), false
}

func bestJob(jobs []Job) Job {
	best := Job{}
	bestCount := -1
	for _, job := range jobs {
		count := jobFieldCount(job)
		if count > bestCount {
			best, bestCount = job, count
		}
	}
	return best
}

func mergeJob(target *Job, source Job, method string, sources map[string]string) bool {
	added := false
	setString := func(name string, destination *string, value string) {
		if *destination == "" && strings.TrimSpace(value) != "" {
			*destination = strings.TrimSpace(value)
			sources[name] = method
			added = true
		}
	}
	setString("title", &target.Title, source.Title)
	setString("company", &target.Company, source.Company)
	setString("description", &target.Description, source.Description)
	setString("location", &target.Location, source.Location)
	setString("workplace_type", &target.WorkplaceType, source.WorkplaceType)
	setString("employment_type", &target.EmploymentType, source.EmploymentType)
	setString("seniority", &target.Seniority, source.Seniority)
	setString("currency", &target.Currency, source.Currency)
	setString("published_at", &target.PublishedAt, source.PublishedAt)
	setString("expires_at", &target.ExpiresAt, source.ExpiresAt)
	setString("external_id", &target.ExternalID, source.ExternalID)
	if len(source.ExternalIDs) > 0 {
		target.ExternalIDs = appendUnique(target.ExternalIDs, source.ExternalIDs...)
		sources["external_ids"] = method
		added = true
	}
	if source.ExternalID != "" {
		target.ExternalIDs = appendUnique(target.ExternalIDs, source.ExternalID)
	}
	setList := func(name string, destination *[]string, value []string) {
		if len(*destination) == 0 && len(value) > 0 {
			*destination = append([]string(nil), value...)
			sources[name] = method
			added = true
		}
	}
	setList("requirements", &target.Requirements, source.Requirements)
	setList("differentials", &target.Differentials, source.Differentials)
	setList("responsibilities", &target.Responsibilities, source.Responsibilities)
	setList("benefits", &target.Benefits, source.Benefits)
	if target.SalaryMin == nil && source.SalaryMin != nil {
		target.SalaryMin = source.SalaryMin
		sources["salary_min"] = method
		added = true
	}
	if target.SalaryMax == nil && source.SalaryMax != nil {
		target.SalaryMax = source.SalaryMax
		sources["salary_max"] = method
		added = true
	}
	return added
}

func hasJobData(job Job) bool {
	job.SourceURL = ""
	return jobFieldCount(job) > 0
}

func jobFieldCount(job Job) int {
	count := 0
	value := reflect.ValueOf(job)
	for index := 0; index < value.NumField(); index++ {
		field := value.Field(index)
		switch field.Kind() {
		case reflect.String:
			if field.String() != "" {
				count++
			}
		case reflect.Slice:
			if field.Len() > 0 {
				count++
			}
		case reflect.Ptr:
			if !field.IsNil() {
				count++
			}
		}
	}
	return count
}

func missingJobFields(job Job) []string {
	var missing []string
	fields := []struct {
		name  string
		value bool
	}{
		{"title", job.Title != ""},
		{"company", job.Company != ""},
		{"description", job.Description != ""},
		{"location", job.Location != ""},
		{"workplace_type", job.WorkplaceType != ""},
		{"employment_type", job.EmploymentType != ""},
		{"seniority", job.Seniority != ""},
		{"salary_min", job.SalaryMin != nil},
		{"salary_max", job.SalaryMax != nil},
		{"currency", job.Currency != ""},
		{"requirements", len(job.Requirements) > 0},
		{"differentials", len(job.Differentials) > 0},
		{"responsibilities", len(job.Responsibilities) > 0},
		{"benefits", len(job.Benefits) > 0},
		{"published_at", job.PublishedAt != ""},
		{"expires_at", job.ExpiresAt != ""},
		{"external_id", job.ExternalID != ""},
	}
	for _, field := range fields {
		if !field.value {
			missing = append(missing, field.name)
		}
	}
	return missing
}

func looksLikeLoginPage(body, rawURL string) bool {
	loginURL := strings.Contains(strings.ToLower(rawURL), "/login") ||
		strings.Contains(strings.ToLower(rawURL), "/signin") ||
		strings.Contains(strings.ToLower(rawURL), "/sign-in")
	passwordForm := strings.Contains(body, `type="password"`) || strings.Contains(body, `type='password'`)
	loginLanguage := containsAny(body, "sign in", "log in", "login", "iniciar sesión", "entrar")
	return loginURL || (passwordForm && loginLanguage)
}

func looksLikeJobPage(body, rawURL string) bool {
	return containsAny(body, "job posting", "job description", "career opportunity", "job opportunity", "vacancy") ||
		containsAny(strings.ToLower(rawURL), "/jobs/", "/job/", "/careers/")
}

func containsAny(text string, values ...string) bool {
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}
