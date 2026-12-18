package scraper

type Job struct {
	Title            string   `json:"title,omitempty"`
	Company          string   `json:"company,omitempty"`
	Description      string   `json:"description,omitempty"`
	Location         string   `json:"location,omitempty"`
	WorkplaceType    string   `json:"workplace_type,omitempty"`
	EmploymentType   string   `json:"employment_type,omitempty"`
	Seniority        string   `json:"seniority,omitempty"`
	SalaryMin        *float64 `json:"salary_min,omitempty"`
	SalaryMax        *float64 `json:"salary_max,omitempty"`
	Currency         string   `json:"currency,omitempty"`
	Requirements     []string `json:"requirements,omitempty"`
	Differentials    []string `json:"differentials,omitempty"`
	Responsibilities []string `json:"responsibilities,omitempty"`
	Benefits         []string `json:"benefits,omitempty"`
	PublishedAt      string   `json:"published_at,omitempty"`
	ExpiresAt        string   `json:"expires_at,omitempty"`
	ExternalID       string   `json:"external_id,omitempty"`
	ExternalIDs      []string `json:"external_ids,omitempty"`
	SourceURL        string   `json:"source_url,omitempty"`
}

type Diagnostics struct {
	JSONLDFound        bool     `json:"json_ld_found"`
	HydrationDataFound bool     `json:"hydration_data_found"`
	PossibleJSRequired bool     `json:"possible_js_required"`
	CaptchaDetected    bool     `json:"captcha_detected"`
	LoginRequired      bool     `json:"login_required"`
	ExecutedExtractors []string `json:"executed_extractors,omitempty"`
	MissingFields      []string `json:"missing_fields"`
	RejectedFields     []string `json:"rejected_fields,omitempty"`
	Limitations        []string `json:"limitations,omitempty"`
}

type QualityAssessment struct {
	Score            int      `json:"quality_score"`
	MissingFields    []string `json:"missing_fields"`
	RejectionReasons []string `json:"rejection_reasons,omitempty"`
	Evidence         []string `json:"evidence,omitempty"`
	Sufficient       bool     `json:"sufficient"`
}

type Result struct {
	ContextError              error             `json:"-"`
	Status                    string            `json:"status"`
	QualityScore              int               `json:"quality_score"`
	Confidence                string            `json:"confidence,omitempty"`
	Reasons                   []string          `json:"reasons,omitempty"`
	BrowserRequired           bool              `json:"browser_required,omitempty"`
	Source                    string            `json:"source"`
	HTTPStatus                int               `json:"http_status"`
	ElapsedMS                 int64             `json:"elapsed_ms"`
	FetchMethod               string            `json:"fetch_method"`
	FallbackUsed              bool              `json:"fallback_used"`
	FallbackReason            string            `json:"fallback_reason,omitempty"`
	HTTPElapsedMS             int64             `json:"http_elapsed_ms"`
	FallbackElapsedMS         int64             `json:"fallback_elapsed_ms"`
	TotalElapsedMS            int64             `json:"total_elapsed_ms"`
	FallbackHTTPStatus        int               `json:"fallback_http_status"`
	FallbackResponseSizeBytes int64             `json:"fallback_response_size_bytes"`
	FallbackError             string            `json:"fallback_error,omitempty"`
	ResponseSizeBytes         int64             `json:"response_size_bytes"`
	ExtractionMethods         []string          `json:"extraction_methods"`
	InferredFields            []string          `json:"inferred_fields,omitempty"`
	Job                       Job               `json:"job"`
	FieldSources              map[string]string `json:"field_sources"`
	Diagnostics               Diagnostics       `json:"diagnostics"`
	Quality                   QualityAssessment `json:"quality"`
	SemanticEvidence          bool              `json:"semantic_evidence"`
	Attempts                  []Attempt         `json:"attempts,omitempty"`
	SelectedFetcher           string            `json:"selected_fetcher,omitempty"`
	Error                     string            `json:"error,omitempty"`
}
