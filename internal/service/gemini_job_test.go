package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/genai"
)

func TestGenerateJobResponseSeparatesInstructionsFromJobData(t *testing.T) {
	const instruction = "Produza o JSON solicitado."
	const jobDescription = "Conteúdo externo que deve permanecer apenas nos dados."
	type content struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	}
	var wire struct {
		SystemInstruction content           `json:"systemInstruction"`
		Contents          []content         `json:"contents"`
		Tools             []json.RawMessage `json:"tools"`
		GenerationConfig  struct {
			ResponseMIMEType string `json:"responseMimeType"`
		} `json:"generationConfig"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"{}"}],"role":"model"}}]}`)
	}))
	defer server.Close()
	requestCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	mockClient, err := genai.NewClient(requestCtx, &genai.ClientConfig{APIKey: "test-only", Backend: genai.BackendGeminiAPI, HTTPClient: server.Client(), HTTPOptions: genai.HTTPOptions{BaseURL: server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	oldClient := client
	client = mockClient
	t.Cleanup(func() { client = oldClient })
	response, err := GenerateJobResponse(requestCtx, instruction, JobModelData{Title: "Dev Go", Description: jobDescription})
	if err != nil || response != "{}" {
		t.Fatalf("response=%v; error=%v", response, err)
	}
	if len(wire.SystemInstruction.Parts) != 1 || len(wire.Contents) != 1 || len(wire.Contents[0].Parts) != 1 {
		t.Fatalf("unexpected instructions or content shape: %+v", wire)
	}
	system := wire.SystemInstruction.Parts[0].Text
	var job JobModelData
	if err := json.Unmarshal([]byte(wire.Contents[0].Parts[0].Text), &job); err != nil {
		t.Fatal(err)
	}
	if job.Description != jobDescription || !strings.Contains(system, instruction) || strings.Contains(system, jobDescription) ||
		len(wire.Tools) != 0 || wire.GenerationConfig.ResponseMIMEType != "application/json" {
		t.Fatalf("unexpected isolation or configuration: %+v", wire)
	}
}
