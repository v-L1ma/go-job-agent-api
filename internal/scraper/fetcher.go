package scraper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
)

type FetchConfig struct {
	Timeout               time.Duration
	UserAgent             string
	MaxBytes              int64
	MaxRedirects          int
	MaxRetries            int
	AllowPrivateAddresses bool
	SameOriginRedirects   bool
}

type FetchResult struct {
	HTML           string
	RawContent     []byte
	RequestedURL   string
	RequestHeaders http.Header
	StatusCode     int
	SizeBytes      int64
	Elapsed        time.Duration
	FinalURL       string
	ContentType    string
	RetryAfter     string
}

type Fetcher struct {
	config FetchConfig
	client *http.Client
}

type DirectHTTPFetcher = Fetcher

func NewDirectHTTPFetcher(config FetchConfig) *DirectHTTPFetcher {
	return NewFetcher(config)
}

func NewFetcher(config FetchConfig) *Fetcher {
	if config.Timeout <= 0 {
		config.Timeout = 15 * time.Second
	}
	if config.UserAgent == "" {
		config.UserAgent = "job-scraper-poc/1.0 (HTTP HTML extraction)"
	}
	if config.MaxBytes <= 0 {
		config.MaxBytes = 5 << 20
	}
	if config.MaxRedirects <= 0 {
		config.MaxRedirects = 10
	}
	if config.MaxRetries <= 0 {
		config.MaxRetries = 2
	}

	client := &http.Client{
		Timeout: config.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > config.MaxRedirects {
				return fmt.Errorf("redirect limit exceeded (%d)", config.MaxRedirects)
			}
			if config.SameOriginRedirects && len(via) > 0 &&
				(req.URL.Scheme != via[0].URL.Scheme || !strings.EqualFold(req.URL.Host, via[0].URL.Host)) {
				return fmt.Errorf("unsafe redirect: origin changed")
			}
			if err := validateTargetURL(req.Context(), req.URL, config.AllowPrivateAddresses); err != nil {
				return fmt.Errorf("unsafe redirect: %w", err)
			}
			return nil
		},
	}
	if !config.AllowPrivateAddresses {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		dialer := &net.Dialer{Timeout: config.Timeout, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve target host: %w", err)
			}
			for _, candidate := range ips {
				if !isPublicAddress(candidate.IP) {
					return nil, fmt.Errorf("unsafe URL: target resolves to a non-public IP address")
				}
			}
			var lastErr error
			for _, candidate := range ips {
				connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
				if dialErr == nil {
					return connection, nil
				}
				lastErr = dialErr
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("host resolved to no IP addresses")
			}
			return nil, lastErr
		}
		client.Transport = transport
	}
	return &Fetcher{config: config, client: client}
}

func (f *Fetcher) Fetch(rawURL string) (FetchResult, error) {
	return f.FetchContext(context.Background(), rawURL)
}

func (f *Fetcher) FetchContext(ctx context.Context, rawURL string) (FetchResult, error) {
	if ctx == nil {
		return FetchResult{}, fmt.Errorf("context must not be nil")
	}
	requestContext, cancel := context.WithTimeout(ctx, f.config.Timeout)
	defer cancel()
	started := time.Now()
	var result FetchResult
	for attempt := 0; attempt <= f.config.MaxRetries; attempt++ {
		var err error
		result, err = f.fetchOnce(requestContext, rawURL)
		if requestContext.Err() != nil {
			return result, err
		}
		retryable := err != nil && isTransientFetchError(err)
		retryable = retryable || result.StatusCode == http.StatusRequestTimeout ||
			result.StatusCode == http.StatusTooManyRequests ||
			result.StatusCode >= http.StatusInternalServerError
		if !retryable || attempt == f.config.MaxRetries {
			result.Elapsed = time.Since(started)
			return result, err
		}
		delay := parseRetryAfter(result.RetryAfter, time.Now())
		if delay <= 0 {
			delay = time.Duration(attempt+1) * 100 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-requestContext.Done():
			timer.Stop()
			result.Elapsed = time.Since(started)
			return result, requestContext.Err()
		case <-timer.C:
		}
	}
	result.Elapsed = time.Since(started)
	return result, fmt.Errorf("HTTP fetch exhausted its retry limit")
}

func (f *Fetcher) fetchOnce(ctx context.Context, rawURL string) (FetchResult, error) {
	if ctx == nil {
		return FetchResult{}, fmt.Errorf("context must not be nil")
	}
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return FetchResult{}, fmt.Errorf("invalid URL: expected an absolute HTTP or HTTPS URL")
	}
	if err := validateTargetURL(ctx, parsed, f.config.AllowPrivateAddresses); err != nil {
		return FetchResult{}, fmt.Errorf("unsafe URL: %w", err)
	}

	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return FetchResult{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", f.config.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	result := FetchResult{RequestedURL: req.URL.String(), RequestHeaders: req.Header.Clone()}

	response, err := f.client.Do(req)
	if err != nil {
		result.Elapsed = time.Since(started)
		return result, fmt.Errorf("request failed: %w", err)
	}
	defer response.Body.Close()

	contentType := response.Header.Get("Content-Type")
	result.StatusCode = response.StatusCode
	result.FinalURL = response.Request.URL.String()
	result.ContentType = contentType
	result.RetryAfter = response.Header.Get("Retry-After")
	result.Elapsed = time.Since(started)

	body, err := io.ReadAll(io.LimitReader(response.Body, f.config.MaxBytes+1))
	if err != nil {
		return result, fmt.Errorf("read response: %w", err)
	}
	result.RawContent = append([]byte(nil), body...)
	if int64(len(body)) > f.config.MaxBytes {
		result.SizeBytes = int64(len(body))
		return result, fmt.Errorf("response exceeds configured limit of %d bytes", f.config.MaxBytes)
	}
	result.SizeBytes = int64(len(body))

	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		if strings.TrimSpace(contentType) == "" {
			return result, fmt.Errorf("missing content type: expected HTML")
		}
		if !isHTMLContentType(contentType) {
			return result, fmt.Errorf("unsupported content type %q: expected HTML", contentType)
		}
	}

	reader, err := charset.NewReader(strings.NewReader(string(body)), contentType)
	if err != nil {
		return result, fmt.Errorf("decode response charset: %w", err)
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, f.config.MaxBytes+1))
	if err != nil {
		return result, fmt.Errorf("decode response body: %w", err)
	}
	if int64(len(decoded)) > f.config.MaxBytes {
		return result, fmt.Errorf("decoded response exceeds configured limit of %d bytes", f.config.MaxBytes)
	}
	result.HTML = string(decoded)
	result.Elapsed = time.Since(started)
	return result, nil
}

func isTransientFetchError(err error) bool {
	var networkError net.Error
	return errors.As(err, &networkError)
}

func (f *Fetcher) Name() string {
	return "direct_http"
}

func (f *Fetcher) FetchDocument(ctx context.Context, rawURL string) (Document, error) {
	result, err := f.FetchContext(ctx, rawURL)
	format := FormatHTML
	if !isHTMLContentType(result.ContentType) {
		format = FormatText
	}
	return Document{
		OriginalURL:    rawURL,
		FinalURL:       result.FinalURL,
		RequestedURL:   result.RequestedURL,
		RequestHeaders: result.RequestHeaders,
		Raw:            []byte(result.HTML),
		RawContent:     result.RawContent,
		Format:         format,
		ContentType:    result.ContentType,
		StatusCode:     result.StatusCode,
		Strategy:       f.Name(),
		Elapsed:        result.Elapsed,
		SizeBytes:      result.SizeBytes,
	}, err
}

func isHTMLContentType(contentType string) bool {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == ""
}

func validateTargetURL(ctx context.Context, target *url.URL, allowPrivate bool) error {
	if target == nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil {
		return fmt.Errorf("expected an absolute HTTP or HTTPS URL")
	}
	if port := target.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return fmt.Errorf("invalid port")
		}
	}
	if allowPrivate {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("localhost targets are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicAddress(ip) {
			return fmt.Errorf("non-public IP addresses are not allowed")
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve target host: %w", err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("target host resolved to no IP addresses")
	}
	for _, candidate := range ips {
		if !isPublicAddress(candidate.IP) {
			return fmt.Errorf("target resolves to a non-public IP address")
		}
	}
	return nil
}

func isPublicAddress(ip net.IP) bool {
	if ip == nil {
		return false
	}
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if address.Is6() && !netip.MustParsePrefix("2000::/3").Contains(address) {
		return false
	}
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() ||
		address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() ||
		address.IsUnspecified() {
		return false
	}
	for _, block := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64",
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20",
	} {
		prefix := netip.MustParsePrefix(block)
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
