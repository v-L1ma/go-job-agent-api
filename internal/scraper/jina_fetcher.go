package scraper

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type JinaConfig struct {
	BaseURL             string
	Timeout             time.Duration
	ClientTimeout       time.Duration
	APIKey              string
	NoCache             bool
	Format              string
	WaitForSelector     string
	AllowPrivateTargets bool
	MaxBytes            int64
	MaxAttempts         int
}

type JinaFetchResult struct {
	Content        string
	RawContent     []byte
	RequestedURL   string
	RequestHeaders http.Header
	StatusCode     int
	SizeBytes      int64
	Elapsed        time.Duration
	ContentType    string
	FinalURL       string
}

type JinaFetcher struct {
	config JinaConfig
	client *http.Client
}

type JinaReaderFetcher = JinaFetcher

func NewJinaReaderFetcher(config JinaConfig) *JinaReaderFetcher {
	return NewJinaFetcher(config)
}

func NewJinaFetcher(config JinaConfig) *JinaFetcher {
	if config.BaseURL == "" {
		config.BaseURL = "https://r.jina.ai"
	}
	if config.Timeout <= 0 {
		config.Timeout = 30 * time.Second
	}
	if config.ClientTimeout <= 0 {
		config.ClientTimeout = 45 * time.Second
	}
	if config.APIKey == "" {
		config.APIKey = os.Getenv("JINA_API_KEY")
	}
	if config.Format == "" {
		config.Format = "markdown"
	}
	if config.MaxBytes <= 0 {
		config.MaxBytes = 5 << 20
	}
	if config.MaxAttempts <= 0 {
		config.MaxAttempts = 3
	}
	client := &http.Client{
		Timeout: config.ClientTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 3 {
				return fmt.Errorf("Jina Reader redirect limit exceeded")
			}
			if len(via) > 0 && (req.URL.Scheme != via[0].URL.Scheme ||
				!strings.EqualFold(req.URL.Host, via[0].URL.Host) || req.URL.User != nil) {
				return fmt.Errorf("Jina Reader redirect changed origin")
			}
			return nil
		},
	}
	if !config.AllowPrivateTargets {
		// Reusa o transporte sem proxy e com validação do IP efetivamente discado.
		client.Transport = NewFetcher(FetchConfig{Timeout: config.ClientTimeout}).client.Transport
	}
	return &JinaFetcher{config: config, client: client}
}

func (f *JinaFetcher) Fetch(ctx context.Context, targetURL string) (JinaFetchResult, error) {
	if ctx == nil {
		return JinaFetchResult{}, fmt.Errorf("context must not be nil")
	}
	requestContext, cancel := context.WithTimeout(ctx, f.config.ClientTimeout)
	defer cancel()
	if f.config.ClientTimeout <= f.config.Timeout {
		return JinaFetchResult{}, fmt.Errorf("Jina HTTP client timeout must exceed the X-Timeout processing limit")
	}
	parsedTarget, err := url.ParseRequestURI(targetURL)
	if err != nil || (parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https") || parsedTarget.Host == "" {
		return JinaFetchResult{}, fmt.Errorf("invalid target URL: expected an absolute HTTP or HTTPS URL")
	}
	if f.config.Format != "markdown" && f.config.Format != "html" && f.config.Format != "text" {
		return JinaFetchResult{}, fmt.Errorf("unsupported Jina response format %q", f.config.Format)
	}
	if err := validateRemoteTargetURL(requestContext, parsedTarget, f.config.AllowPrivateTargets); err != nil {
		return JinaFetchResult{}, fmt.Errorf("unsafe target URL: %w", err)
	}

	base, err := url.Parse(f.config.BaseURL)
	if err != nil || base == nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		(!f.config.AllowPrivateTargets && base.Scheme != "https") {
		return JinaFetchResult{}, fmt.Errorf("invalid Jina Reader base URL")
	}
	if err := validateTargetURL(requestContext, base, f.config.AllowPrivateTargets); err != nil {
		return JinaFetchResult{}, fmt.Errorf("invalid Jina Reader base URL")
	}
	readerURL := jinaReaderURL(f.config.BaseURL, parsedTarget)

	started := time.Now()
	var result JinaFetchResult
	for attempt := 1; attempt <= f.config.MaxAttempts; attempt++ {
		request, err := http.NewRequestWithContext(requestContext, http.MethodGet, readerURL, nil)
		if err != nil {
			return result, fmt.Errorf("create Jina Reader request: %w", err)
		}
		request.Header.Set("X-Timeout", strconv.Itoa(maxInt(1, int(f.config.Timeout.Seconds()))))
		request.Header.Set("X-No-Cache", strconv.FormatBool(f.config.NoCache))
		request.Header.Set("X-Respond-With", f.config.Format)
		if f.config.WaitForSelector != "" {
			request.Header.Set("X-Wait-For-Selector", f.config.WaitForSelector)
		}
		request.Header.Set("Accept", "text/markdown, text/html;q=0.9, text/plain;q=0.8")
		if f.config.APIKey != "" {
			request.Header.Set("Authorization", "Bearer "+f.config.APIKey)
		}
		result.RequestedURL = request.URL.String()
		result.RequestHeaders = request.Header.Clone()
		result.RequestHeaders.Del("Authorization")

		response, err := f.client.Do(request)
		if err != nil {
			result.Elapsed = time.Since(started)
			return result, fmt.Errorf("Jina Reader request failed: %w", err)
		}
		result.StatusCode = response.StatusCode
		result.ContentType = response.Header.Get("Content-Type")
		result.FinalURL = response.Header.Get("X-Target-URL")
		if result.FinalURL != "" {
			final, err := url.ParseRequestURI(result.FinalURL)
			if err != nil || validateRemoteTargetURL(requestContext, final, f.config.AllowPrivateTargets) != nil {
				response.Body.Close()
				return result, fmt.Errorf("unsafe target URL reported by Jina Reader")
			}
		}
		retryAfter := response.Header.Get("Retry-After")
		body, readErr := io.ReadAll(io.LimitReader(response.Body, f.config.MaxBytes+1))
		response.Body.Close()
		result.SizeBytes = int64(len(body))
		if readErr != nil {
			result.Elapsed = time.Since(started)
			return result, fmt.Errorf("read Jina Reader response: %w", readErr)
		}
		if int64(len(body)) > f.config.MaxBytes {
			result.Elapsed = time.Since(started)
			return result, fmt.Errorf("Jina Reader response exceeds configured limit of %d bytes", f.config.MaxBytes)
		}
		result.Content = string(body)
		result.RawContent = append([]byte(nil), body...)
		if response.StatusCode == http.StatusRequestTimeout ||
			response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			if attempt == f.config.MaxAttempts {
				result.Elapsed = time.Since(started)
				return result, fmt.Errorf("Jina Reader returned HTTP %d after %d attempts", response.StatusCode, attempt)
			}
			delay := parseRetryAfter(retryAfter, time.Now())
			if delay <= 0 {
				delay = time.Duration(attempt) * 250 * time.Millisecond
			}
			timer := time.NewTimer(delay)
			select {
			case <-requestContext.Done():
				timer.Stop()
				result.Elapsed = time.Since(started)
				return result, fmt.Errorf("Jina Reader retry cancelled: %w", requestContext.Err())
			case <-timer.C:
			}
			continue
		}
		if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
			result.Elapsed = time.Since(started)
			return result, fmt.Errorf("Jina Reader returned HTTP %d", response.StatusCode)
		}

		result.Elapsed = time.Since(started)
		return result, nil
	}
	result.Elapsed = time.Since(started)
	return result, fmt.Errorf("Jina Reader request exhausted its attempt limit")
}

func jinaReaderURL(baseURL string, target *url.URL) string {
	targetWithoutQuery := *target
	targetQuery := targetWithoutQuery.RawQuery
	hadQuery := targetWithoutQuery.ForceQuery || targetQuery != ""
	targetWithoutQuery.RawQuery = ""
	targetWithoutQuery.ForceQuery = false
	targetWithoutQuery.Fragment = ""
	targetWithoutQuery.RawFragment = ""

	readerURL := strings.TrimRight(baseURL, "/") + "/" + targetWithoutQuery.String()
	if hadQuery {
		readerURL += "%3F" + targetQuery
	}
	return readerURL
}

func (f *JinaFetcher) Name() string {
	return "jina_" + f.config.Format
}

func (f *JinaFetcher) FetchDocument(ctx context.Context, targetURL string) (Document, error) {
	result, err := f.Fetch(ctx, targetURL)
	format := DocumentFormat(f.config.Format)
	finalURL := result.FinalURL
	if finalURL == "" {
		finalURL = targetURL
	}
	return Document{
		OriginalURL:    targetURL,
		FinalURL:       finalURL,
		Raw:            []byte(result.Content),
		RawContent:     result.RawContent,
		RequestedURL:   result.RequestedURL,
		RequestHeaders: result.RequestHeaders,
		Format:         format,
		ContentType:    result.ContentType,
		StatusCode:     result.StatusCode,
		Strategy:       f.Name(),
		Elapsed:        result.Elapsed,
		SizeBytes:      result.SizeBytes,
	}, err
}

func validateRemoteTargetURL(ctx context.Context, target *url.URL, allowPrivate bool) error {
	if err := validateTargetURL(ctx, target, allowPrivate); err != nil {
		return err
	}
	query, err := url.ParseQuery(target.RawQuery)
	if err != nil {
		return fmt.Errorf("invalid target query parameters")
	}
	for key := range query {
		key = strings.ReplaceAll(strings.ToLower(key), "-", "_")
		switch key {
		case "access_token", "refresh_token", "id_token", "token", "api_key", "apikey", "password", "passwd",
			"authorization", "auth", "client_secret", "credential", "signature", "sig", "x_amz_signature", "x_goog_signature":
			return fmt.Errorf("target query contains credential parameters")
		}
	}
	return nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(value); err == nil {
		return retryAt.Sub(now)
	}
	return 0
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}
