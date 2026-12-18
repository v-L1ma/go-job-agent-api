package service

// Testes do PDF de currículo: as seções extras (Idiomas, Certificações,
// Projetos...) precisam ser renderizadas sem derrubar a geração, e entradas
// vazias precisam ser puladas em vez de virarem linhas em branco.

import (
	"bytes"
	"job-agent-api/internal/dto"
	"testing"
)

func TestGeneratePDFRendersSecoesExtras(t *testing.T) {
	cv := dto.GeneratedCv{
		Nome:   "Ana Souza",
		Email:  "ana@email.com",
		Resumo: "Desenvolvedora backend.",
		Skills: []string{"Go"},
		SecoesExtras: []dto.SecaoExtra{
			{Titulo: "Idiomas", Conteudo: "Inglês — Avançado\nEspanhol — Básico"},
			{Titulo: "Certificações", Conteudo: "AWS SAA — 2024"},
		},
	}

	pdfBytes, err := GeneratePDF(cv)
	if err != nil {
		t.Fatalf("gerar PDF com seções extras: %v", err)
	}
	if len(pdfBytes) == 0 {
		t.Fatal("PDF veio vazio")
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF")) {
		t.Errorf("conteúdo não parece um PDF: %.8q", pdfBytes)
	}
}

func TestGeneratePDFSkipsEmptySecoesExtras(t *testing.T) {
	// Entradas totalmente vazias são puladas; as preenchidas continuam.
	cv := dto.GeneratedCv{
		Nome: "Ana Souza",
		SecoesExtras: []dto.SecaoExtra{
			{Titulo: "", Conteudo: ""},
			{Titulo: "   ", Conteudo: "  "},
			{Titulo: "Idiomas", Conteudo: "Inglês — Avançado"},
		},
	}

	pdfBytes, err := GeneratePDF(cv)
	if err != nil {
		t.Fatalf("gerar PDF com seções vazias: %v", err)
	}
	if len(pdfBytes) == 0 {
		t.Fatal("PDF veio vazio")
	}
}

func TestGeneratePDFWithoutSecoesExtras(t *testing.T) {
	// Retrocompatibilidade: currículo antigo (SecoesExtras nil) segue gerando.
	cv := dto.GeneratedCv{
		Nome:   "Ana Souza",
		Skills: []string{"Go", "PostgreSQL"},
		Experiencias: []dto.Experiencia{
			{Cargo: "Backend", Empresa: "Empresa X", DataInicio: "2020-01", DataFim: "2023-12", Descricao: "APIs em Go"},
		},
	}

	pdfBytes, err := GeneratePDF(cv)
	if err != nil {
		t.Fatalf("gerar PDF sem seções extras: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF")) {
		t.Errorf("conteúdo não parece um PDF: %.8q", pdfBytes)
	}
}
