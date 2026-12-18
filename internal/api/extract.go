package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"job-agent-api/internal/scraper"
	"job-agent-api/internal/service"

	"github.com/labstack/echo/v5"
)

type Extractor interface {
	ScrapeContext(context.Context, string) scraper.Result
}

type ExtractHandler struct {
	extractor Extractor
	active    chan struct{}
	rate      *service.RateLimiter
}

type extractRequest struct {
	URL string `json:"url" validate:"required"`
}

func NewExtractHandler(extractor Extractor) *ExtractHandler {
	return &ExtractHandler{
		extractor: extractor,
		active:    make(chan struct{}, 3),
		rate:      service.NewRateLimiter(12, time.Minute),
	}
}

func (h *ExtractHandler) Handle(c *echo.Context) error {
	r := c.Request()
	const maxBodyBytes = 8 << 10
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if len(body) > maxBodyBytes {
		return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{"error": "O corpo da requisição excede 8 KiB."})
	}
	if !json.Valid(body) {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Informe a URL da vaga em um objeto JSON."})
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	var req extractRequest
	if err := c.Bind(&req); err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			return c.JSON(http.StatusRequestEntityTooLarge, map[string]string{"error": "O corpo da requisição excede 8 KiB."})
		}
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(&req); err != nil {
		return JSONError(c, http.StatusBadRequest, err.Error())
	}
	req.URL = strings.TrimSpace(req.URL)
	target, err := url.ParseRequestURI(req.URL)
	if err != nil || target.Hostname() == "" || target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "Informe uma URL HTTP ou HTTPS válida e sem credenciais."})
	}
	if h.extractor == nil {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "Serviço de extração indisponível."})
	}
	select {
	case h.active <- struct{}{}:
		defer func() { <-h.active }()
	default:
		return c.JSON(http.StatusTooManyRequests, map[string]string{"error": "Há extrações demais em andamento. Tente novamente mais tarde."})
	}
	if !h.rate.Allow("extract") {
		return c.JSON(http.StatusTooManyRequests, map[string]string{"error": "Limite de extrações atingido. Tente novamente mais tarde."})
	}
	result := h.extractor.ScrapeContext(r.Context(), req.URL)
	status := http.StatusOK
	if result.Status == "error" || result.Status == "request_failed" || result.Status == "fetch_failed" ||
		errors.Is(result.ContextError, context.Canceled) || errors.Is(result.ContextError, context.DeadlineExceeded) {
		status = http.StatusBadGateway
	}
	// Erros do transporte podem conter URLs completas ou detalhes da infraestrutura.
	if result.Error != "" {
		result.Error = "Não foi possível concluir a extração."
	}
	if result.FallbackError != "" {
		result.FallbackError = "Uma estratégia alternativa falhou."
	}
	logger := c.Echo().Logger
	logger.Info("Extração de vaga concluída", "status", result.Status, "estrategia", result.SelectedFetcher,
		"fallback", result.FallbackUsed, "tempo_ms", result.TotalElapsedMS, "campos_ausentes", result.Diagnostics.MissingFields)
	result.Attempts = append([]scraper.Attempt(nil), result.Attempts...)
	for i := range result.Attempts {
		attempt := &result.Attempts[i]
		logger.Debug("Tentativa de extração", "estrategia", attempt.Fetcher, "status", attempt.Status,
			"status_http", attempt.HTTPStatus, "tempo_ms", attempt.ElapsedMS,
			"motivo_fallback", attempt.FallbackReason, "validacao", attempt.ValidationResult)
		if attempt.Error != "" {
			attempt.Error = "A tentativa não foi concluída com sucesso."
		}
	}
	// Preserva o formato anterior para investigação, após sanitizar os erros.
	logger.Info("Resultado da extração para investigação", "resultado", result)
	if status != http.StatusOK || result.Status != "success" {
		return c.JSON(status, result)
	}
	aiContext, err := (scraper.AIContextBuilder{}).Build(result)
	if err != nil {
		logger.Error("Falha ao preparar contexto de IA da vaga", "error", err)
		return c.JSON(http.StatusBadGateway, map[string]string{"error": "Não foi possível preparar os dados da vaga."})
	}
	return c.JSON(status, map[string]*scraper.JobAIContext{"ai_context": aiContext})
}
