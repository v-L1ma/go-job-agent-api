package scraper

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type DocumentFormat string

const (
	FormatHTML     DocumentFormat = "html"
	FormatMarkdown DocumentFormat = "markdown"
	FormatText     DocumentFormat = "text"
)

type Document struct {
	OriginalURL    string
	FinalURL       string
	RequestedURL   string
	RequestHeaders http.Header
	Raw            []byte
	RawContent     []byte
	Format         DocumentFormat
	ContentType    string
	StatusCode     int
	Strategy       string
	Elapsed        time.Duration
	SizeBytes      int64
}

type DocumentFetcher interface {
	Name() string
	FetchDocument(context.Context, string) (Document, error)
}

type Extractor[T any] interface {
	Supports(Document) bool
	Extract(context.Context, Document) (T, error)
}

type QualityValidator[T any] interface {
	Validate(T) QualityAssessment
}

type Normalizer[T any] interface {
	Merge(current, next T) T
}

type EngineConfig struct {
	GlobalTimeout  time.Duration
	AttemptTimeout time.Duration
	MaxAttempts    int
	RateLimit      time.Duration
}

type Attempt struct {
	Fetcher               string      `json:"fetcher"`
	Status                string      `json:"status"`
	ElapsedMS             int64       `json:"elapsed_ms"`
	QualityScore          int         `json:"quality_score"`
	HTTPStatus            int         `json:"http_status,omitempty"`
	ResponseSizeBytes     int64       `json:"response_size_bytes,omitempty"`
	ExtractionMethods     []string    `json:"extraction_methods,omitempty"`
	ValidFields           []string    `json:"valid_fields,omitempty"`
	RejectedFields        []string    `json:"rejected_fields,omitempty"`
	MissingRequiredFields []string    `json:"missing_required_fields,omitempty"`
	ValidationResult      string      `json:"validation_result,omitempty"`
	FallbackReason        string      `json:"fallback_reason,omitempty"`
	Diagnostics           Diagnostics `json:"diagnostics,omitempty"`
	Reasons               []string    `json:"reasons,omitempty"`
	BrowserRequired       bool        `json:"browser_required,omitempty"`
	Error                 string      `json:"error,omitempty"`
}

type AttemptDiagnostics struct {
	ExtractionMethods     []string
	ValidFields           []string
	RejectedFields        []string
	MissingRequiredFields []string
	ValidationResult      string
	FallbackReason        string
	Diagnostics           Diagnostics
	Reasons               []string
	BrowserRequired       bool
}

type PipelineResult[T any] struct {
	Data            T
	Assessment      QualityAssessment
	Attempts        []Attempt
	SelectedFetcher string
	Elapsed         time.Duration
}

type FallbackEngine[T any] struct {
	Fetchers         []DocumentFetcher
	Extractors       []Extractor[T]
	Validator        QualityValidator[T]
	Normalizer       Normalizer[T]
	Config           EngineConfig
	Stop             func(T) bool
	StopOnFetchError func(error) bool
	AttemptError     func(T) string
	AttemptStatus    func(T) string
	DiagnoseAttempt  func(T, QualityAssessment) AttemptDiagnostics
	FetchFailure     func(T, Document, error) T
	OnDocument       func(Document)
	OnAttempt        func(Document, Attempt, T, QualityAssessment)
	Wait             func(context.Context) error
}

type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (l *rateLimiter) Wait(ctx context.Context) error {
	if l == nil || l.interval <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	start := now
	if l.next.After(start) {
		start = l.next
	}
	l.next = start.Add(l.interval)
	delay := time.Until(start)
	l.mu.Unlock()
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (e *FallbackEngine[T]) Run(ctx context.Context, targetURL string, initial T) (PipelineResult[T], error) {
	if ctx == nil {
		return PipelineResult[T]{Data: initial}, fmt.Errorf("context must not be nil")
	}
	if len(e.Fetchers) == 0 || len(e.Extractors) == 0 || e.Validator == nil || e.Normalizer == nil {
		return PipelineResult[T]{Data: initial}, fmt.Errorf("fallback engine requires fetchers, extractors, validator, and normalizer")
	}

	config := e.Config
	if config.MaxAttempts <= 0 || config.MaxAttempts > len(e.Fetchers) {
		config.MaxAttempts = len(e.Fetchers)
	}
	runContext := ctx
	cancel := func() {}
	if config.GlobalTimeout > 0 {
		runContext, cancel = context.WithTimeout(ctx, config.GlobalTimeout)
	}
	defer cancel()

	started := time.Now()
	result := PipelineResult[T]{Data: initial, Attempts: make([]Attempt, 0, config.MaxAttempts)}
	result.Assessment = e.Validator.Validate(initial)
	seen := make(map[string]bool)
	lastAttempt := time.Time{}
	for _, fetcher := range e.Fetchers {
		if len(result.Attempts) >= config.MaxAttempts {
			break
		}
		if err := runContext.Err(); err != nil {
			break
		}
		name := strings.TrimSpace(fetcher.Name())
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if e.Wait != nil {
			if err := e.Wait(runContext); err != nil {
				result.Attempts = append(result.Attempts, Attempt{Fetcher: name, Status: "cancelled", Error: err.Error()})
				result.Elapsed = time.Since(started)
				return result, err
			}
		} else if !lastAttempt.IsZero() && config.RateLimit > 0 {
			delay := config.RateLimit - time.Since(lastAttempt)
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-runContext.Done():
					timer.Stop()
					result.Attempts = append(result.Attempts, Attempt{Fetcher: name, Status: "cancelled", Error: runContext.Err().Error()})
					result.Elapsed = time.Since(started)
					return result, runContext.Err()
				case <-timer.C:
				}
			}
		}

		attemptStarted := time.Now()
		attemptContext := runContext
		attemptCancel := func() {}
		if config.AttemptTimeout > 0 {
			attemptContext, attemptCancel = context.WithTimeout(runContext, config.AttemptTimeout)
		}
		document, fetchErr := fetcher.FetchDocument(attemptContext, targetURL)
		lastAttempt = time.Now()

		attempt := Attempt{Fetcher: name, HTTPStatus: document.StatusCode, ResponseSizeBytes: document.SizeBytes}
		if fetchErr != nil {
			if e.OnDocument != nil {
				e.OnDocument(document)
			}
			attemptCancel()
			attempt.Status = "fetch_failed"
			attempt.Error = fetchErr.Error()
			attempt.MissingRequiredFields = []string{"title", "description"}
			attempt.ValidationResult = "fetch_failed"
			attempt.FallbackReason = "Fetcher failed before extraction"
			attempt.ElapsedMS = time.Since(attemptStarted).Milliseconds()
			if e.FetchFailure != nil {
				result.Data = e.FetchFailure(result.Data, document, fetchErr)
				result.Assessment = e.Validator.Validate(result.Data)
				if e.AttemptStatus != nil {
					if status := e.AttemptStatus(result.Data); status == "blocked" || status == "login_required" {
						attempt.Status = status
					}
				}
			}
			var empty T
			emptyAssessment := e.Validator.Validate(empty)
			attempt.QualityScore = emptyAssessment.Score
			if e.OnAttempt != nil {
				e.OnAttempt(document, attempt, empty, emptyAssessment)
			}
			result.Attempts = append(result.Attempts, attempt)
			if terminalHTTPStatus(document) ||
				(e.StopOnFetchError != nil && e.StopOnFetchError(fetchErr)) {
				break
			}
			continue
		}
		document.OriginalURL = targetURL
		document.Strategy = name
		if document.SizeBytes == 0 {
			document.SizeBytes = int64(len(document.Raw))
		}
		if e.OnDocument != nil {
			e.OnDocument(document)
		}
		extracted := false
		var attemptData T
		hasAttemptData := false
		previousScore := result.Assessment.Score
		for _, extractor := range e.Extractors {
			if !extractor.Supports(document) {
				continue
			}
			value, err := extractor.Extract(attemptContext, document)
			if err != nil {
				attempt.Error = appendError(attempt.Error, err.Error())
				continue
			}
			if hasAttemptData {
				attemptData = e.Normalizer.Merge(attemptData, value)
			} else {
				attemptData = value
				hasAttemptData = true
			}
			result.Data = e.Normalizer.Merge(result.Data, value)
			if e.AttemptError != nil {
				attempt.Error = appendError(attempt.Error, e.AttemptError(value))
			}
			extracted = true
		}
		attemptCancel()
		result.Assessment = e.Validator.Validate(result.Data)
		attemptAssessment := QualityAssessment{}
		if hasAttemptData {
			attemptAssessment = e.Validator.Validate(attemptData)
		}
		attempt.QualityScore = attemptAssessment.Score
		attempt.ElapsedMS = time.Since(attemptStarted).Milliseconds()
		if hasAttemptData && e.DiagnoseAttempt != nil {
			details := e.DiagnoseAttempt(attemptData, attemptAssessment)
			attempt.ExtractionMethods = details.ExtractionMethods
			attempt.ValidFields = details.ValidFields
			attempt.RejectedFields = details.RejectedFields
			attempt.MissingRequiredFields = details.MissingRequiredFields
			attempt.ValidationResult = details.ValidationResult
			attempt.FallbackReason = details.FallbackReason
			attempt.Diagnostics = details.Diagnostics
			attempt.Reasons = details.Reasons
			attempt.BrowserRequired = details.BrowserRequired
		}
		attemptStatus := ""
		if hasAttemptData && e.AttemptStatus != nil {
			attemptStatus = e.AttemptStatus(attemptData)
		}
		if attemptStatus == "blocked" || attemptStatus == "login_required" {
			attempt.Status = attemptStatus
		} else if document.StatusCode >= 400 {
			attempt.Status = "fetch_failed"
		} else if attemptAssessment.Sufficient {
			attempt.Status = "success"
			if result.Assessment.Sufficient {
				result.SelectedFetcher = name
			}
		} else if attemptStatus != "" {
			attempt.Status = attemptStatus
		} else if attempt.Error != "" && !extracted {
			attempt.Status = "extraction_failed"
		} else if extracted {
			attempt.Status = "insufficient_content"
			if result.Assessment.Score > previousScore {
				result.SelectedFetcher = name
			}
		} else {
			attempt.Status = "unsupported_content"
		}
		if result.Assessment.Sufficient && result.SelectedFetcher == "" {
			result.SelectedFetcher = name
		}
		if e.OnAttempt != nil {
			e.OnAttempt(document, attempt, attemptData, attemptAssessment)
		}
		result.Attempts = append(result.Attempts, attempt)
		if result.Assessment.Sufficient || terminalHTTPStatus(document) || (e.Stop != nil && e.Stop(result.Data)) {
			break
		}
	}
	result.Elapsed = time.Since(started)
	if err := runContext.Err(); err != nil && (len(result.Attempts) == 0 ||
		!result.Assessment.Sufficient) {
		return result, err
	}
	return result, nil
}

func terminalHTTPStatus(document Document) bool {
	switch document.StatusCode {
	case 401, 403, 407, 429:
		return true
	case 404, 410:
		return document.Strategy == "direct_http"
	default:
		return false
	}
}

func appendError(existing, next string) string {
	if next == "" {
		return existing
	}
	if existing == "" {
		return next
	}
	return existing + "; " + next
}
