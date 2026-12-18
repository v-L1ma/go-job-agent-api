package app

// O Echo panicna ao registrar rotas conflitantes (mesmo método + path, ou
// literal vs. parâmetro no mesmo segmento). Este teste garante que o
// registro completo sobrevive e que as rotas novas de currículo melhorado
// estão expostas nos paths contratados.

import (
	"net/http"
	"testing"
)

func TestRegisterRoutesExposesImprovedCvRoutes(t *testing.T) {
	e := New(Dependencies{})

	want := []struct {
		method string
		path   string
	}{
		// Novas rotas de currículo melhorado.
		{http.MethodPost, "/api/v1/cv-analysis/improved-cv"},
		{http.MethodPost, "/api/v1/cv-analysis/public/improved-cv"},
		{http.MethodPost, "/api/v1/jobs/:jobId/cv"},
		// Vizinhas que precisam continuar intactas.
		{http.MethodPost, "/api/v1/cv-analysis"},
		{http.MethodGet, "/api/v1/cv-analysis"},
		{http.MethodGet, "/api/v1/cv-analysis/:analysisId"},
		{http.MethodPost, "/api/v1/cv-analysis/public"},
	}

	for _, r := range want {
		if _, err := e.Router().Routes().FindByMethodPath(r.method, r.path); err != nil {
			t.Errorf("rota %s %s não foi registrada: %v", r.method, r.path, err)
		}
	}
}
