package scraper

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"regexp"
	"strings"
	"unicode"
)

// Security note for downstream LLM integration:
// Text sanitization and structural separation reduce noise and strip executable HTML/scripts,
// but they are NOT a complete defense against prompt injection.
// Future LLM integrations MUST:
// 1. Isolate JobAIContext as untrusted structured data separated from system instructions.
// 2. Validate LLM outputs against strict schemas and business rules before use.
// 3. Enforce least-privilege permissions (no arbitrary tool execution driven by job content).

// SalaryContext represents normalized compensation bounds without raw scraper metadata.
type SalaryContext struct {
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Currency string   `json:"currency,omitempty"`
}

// JobAIContext is a compact, sanitized, deduplicated representation of a job posting
// prepared for downstream LLM consumption without internal scraper metadata.
type JobAIContext struct {
	Title            string         `json:"title,omitempty"`
	Company          string         `json:"company,omitempty"`
	Description      string         `json:"description,omitempty"`
	Location         string         `json:"location,omitempty"`
	WorkplaceType    string         `json:"workplace_type,omitempty"`
	Seniority        string         `json:"seniority,omitempty"`
	EmploymentType   string         `json:"employment_type,omitempty"`
	Requirements     []string       `json:"requirements,omitempty"`
	Responsibilities []string       `json:"responsibilities,omitempty"`
	Differentials    []string       `json:"differentials,omitempty"`
	Benefits         []string       `json:"benefits,omitempty"`
	Salary           *SalaryContext `json:"salary,omitempty"`
}

// AIContextMetrics reports byte-size reduction and deduplication counts for diagnostics.
// Metrics are intentionally excluded from JobAIContext so they are never sent to an LLM.
type AIContextMetrics struct {
	FullJSONBytes            int     `json:"full_json_bytes"`
	OriginalJobBytes         int     `json:"original_job_bytes"`
	AIContextBytes           int     `json:"ai_context_bytes"`
	BytesRemovedFromFull     int     `json:"bytes_removed_from_full"`
	BytesRemovedFromJob      int     `json:"bytes_removed_from_job"`
	ReductionPercentFromFull float64 `json:"reduction_percent_from_full"`
	ReductionPercentFromJob  float64 `json:"reduction_percent_from_job"`
	DuplicatesRemoved        int     `json:"duplicates_removed"`
}

// AIContextBuilder transforms a validated extraction Result into a JobAIContext.
type AIContextBuilder struct{}

// Build constructs a clean, deduplicated JobAIContext from a valid extraction Result.
// The input Result is never mutated.
func (b AIContextBuilder) Build(result Result) (*JobAIContext, error) {
	ctx, _, err := b.BuildWithMetrics(result)
	return ctx, err
}

// BuildWithMetrics constructs a JobAIContext and computes byte-reduction metrics
// against the original Result and Job payloads. The input Result is never mutated.
func (b AIContextBuilder) BuildWithMetrics(result Result) (*JobAIContext, AIContextMetrics, error) {
	if result.Status != "success" {
		return nil, AIContextMetrics{}, fmt.Errorf("invalid extraction result for AI context: status=%q", result.Status)
	}
	if !result.Quality.Sufficient {
		return nil, AIContextMetrics{}, fmt.Errorf("insufficient extraction quality for AI context (score=%d)", result.Quality.Score)
	}

	job := result.Job
	ctx := &JobAIContext{
		Title:          normalizeSingleLine(sanitizeText(job.Title)),
		Company:        normalizeSingleLine(sanitizeText(job.Company)),
		Location:       normalizeLocation(sanitizeText(job.Location)),
		WorkplaceType:  normalizeWorkplaceTypeValue(sanitizeText(job.WorkplaceType)),
		Seniority:      normalizeSeniorityValue(sanitizeText(job.Seniority)),
		EmploymentType: normalizeEmploymentTypeValue(sanitizeText(job.EmploymentType)),
		Salary:         buildSalaryContext(job),
	}

	if isPlaceholder(ctx.Title) {
		ctx.Title = ""
	}
	if isPlaceholder(ctx.Company) {
		ctx.Company = ""
	}
	if isPlaceholder(ctx.Location) {
		ctx.Location = ""
	}

	dups := 0
	seenLists := make(map[string]bool)

	var d int
	ctx.Requirements, d = cleanAndDeduplicateList(job.Requirements, seenLists)
	dups += d
	ctx.Responsibilities, d = cleanAndDeduplicateList(job.Responsibilities, seenLists)
	dups += d
	ctx.Differentials, d = cleanAndDeduplicateList(job.Differentials, seenLists)
	dups += d
	ctx.Benefits, d = cleanAndDeduplicateList(job.Benefits, seenLists)
	dups += d

	rawDesc := cleanDescriptionForAI(job.Description)

	// Handle cases (such as Gupy hydration) where a single-item responsibilities
	// entry duplicates the entire job description. Preserve Description and drop
	// the redundant blob from Responsibilities.
	if rawDesc != "" && len(ctx.Responsibilities) == 1 {
		if normalizeForCompare(ctx.Responsibilities[0]) == normalizeForCompare(rawDesc) {
			ctx.Responsibilities = nil
			dups++
		}
	}

	// Rebuild seenStructured from remaining structured lists for description deduplication.
	seenStructured := make(map[string]bool)
	for _, list := range [][]string{ctx.Requirements, ctx.Responsibilities, ctx.Differentials, ctx.Benefits} {
		for _, item := range list {
			key := normalizeForCompare(item)
			if len(strings.Fields(key)) >= 2 || len(key) >= 8 {
				seenStructured[key] = true
			}
		}
	}

	var descDups int
	ctx.Description, descDups = deduplicateDescription(rawDesc, ctx.Title, ctx.Location, seenStructured)
	dups += descDups

	if ctx.Title == "" || (ctx.Description == "" && len(ctx.Requirements) == 0 && len(ctx.Responsibilities) == 0) {
		return nil, AIContextMetrics{}, fmt.Errorf("insufficient job content after sanitization and normalization")
	}

	metrics := computeAIContextMetrics(result, ctx, dups)
	return ctx, metrics, nil
}

func computeAIContextMetrics(result Result, ctx *JobAIContext, duplicatesRemoved int) AIContextMetrics {
	fullBytes, _ := json.Marshal(result)
	jobBytes, _ := json.Marshal(result.Job)
	aiBytes, _ := json.Marshal(ctx)

	fullLen := len(fullBytes)
	jobLen := len(jobBytes)
	aiLen := len(aiBytes)

	return AIContextMetrics{
		FullJSONBytes:            fullLen,
		OriginalJobBytes:         jobLen,
		AIContextBytes:           aiLen,
		BytesRemovedFromFull:     fullLen - aiLen,
		BytesRemovedFromJob:      jobLen - aiLen,
		ReductionPercentFromFull: reductionPercent(fullLen, aiLen),
		ReductionPercentFromJob:  reductionPercent(jobLen, aiLen),
		DuplicatesRemoved:        duplicatesRemoved,
	}
}

func reductionPercent(original, compacted int) float64 {
	if original <= 0 {
		return 0
	}
	pct := (float64(original-compacted) / float64(original)) * 100.0
	return math.Round(pct*100) / 100
}

func buildSalaryContext(job Job) *SalaryContext {
	currency := strings.ToUpper(normalizeSingleLine(sanitizeText(job.Currency)))
	if isPlaceholder(currency) {
		currency = ""
	}
	if job.SalaryMin == nil && job.SalaryMax == nil && currency == "" {
		return nil
	}
	salary := &SalaryContext{Currency: currency}
	if job.SalaryMin != nil {
		v := *job.SalaryMin
		salary.Min = &v
	}
	if job.SalaryMax != nil {
		v := *job.SalaryMax
		salary.Max = &v
	}
	return salary
}

var (
	dangerousHTMLBlockPattern = regexp.MustCompile(`(?is)<\s*script\b[^>]*>.*?<\s*/\s*script\s*>|<\s*style\b[^>]*>.*?<\s*/\s*style\s*>|<\s*iframe\b[^>]*>.*?<\s*/\s*iframe\s*>|<\s*object\b[^>]*>.*?<\s*/\s*object\s*>|<\s*embed\b[^>]*>.*?<\s*/\s*embed\s*>|<\s*noscript\b[^>]*>.*?<\s*/\s*noscript\s*>`)
	htmlCommentPattern        = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlBlockBreakPattern     = regexp.MustCompile(`(?i)<\s*(br\s*/?|/?p|/?div|/?li|/?tr|/?h[1-6]|/?ul|/?ol|/?section|/?article)\b[^>]*>`)
	anyHTMLTagPattern         = regexp.MustCompile(`<[^>]+>`)
	mdLinkPattern             = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	mdBoldItalicPattern       = regexp.MustCompile(`(\*\*|__|~~)`)
	mdInlineCodePattern       = regexp.MustCompile("`+")
	mdHeadingPrefixPattern    = regexp.MustCompile(`^#{1,6}\s+`)
	bulletPrefixPattern       = regexp.MustCompile(`^(?:[-*•·–—]+|\d+[.)])\s+`)
	multiSpacePattern         = regexp.MustCompile(`[ \t]+`)
	multiNewlinePattern       = regexp.MustCompile(`\n{3,}`)
	commaSpacePattern         = regexp.MustCompile(`\s*,\s*`)
	copyrightPattern          = regexp.MustCompile(`(?i)(?:©|\bcopyright\b|\btodos os direitos reservados\b|\ball rights reserved\b)`)
	trailingPromoPattern      = regexp.MustCompile(`(?i)(?:\s*(?:esperamos você neste time!?|venha fazer parte do nosso time!?|candidate-se agora!?|apply now!?|compartilhe esta vaga\.?|share this job\.?)\s*)$`)
)

// sanitizeText removes executable HTML, comments, invisible control characters,
// and unsafe URI schemes while preserving readable line breaks.
func sanitizeText(input string) string {
	if strings.TrimSpace(input) == "" {
		return ""
	}
	text := strings.ReplaceAll(input, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = dangerousHTMLBlockPattern.ReplaceAllString(text, "\n")
	text = htmlCommentPattern.ReplaceAllString(text, " ")
	text = htmlBlockBreakPattern.ReplaceAllString(text, "\n")
	text = anyHTMLTagPattern.ReplaceAllString(text, " ")
	text = html.UnescapeString(text)

	// Convert markdown links [label](url) to label, dropping javascript:/data: links.
	text = mdLinkPattern.ReplaceAllStringFunc(text, func(match string) string {
		parts := mdLinkPattern.FindStringSubmatch(match)
		if len(parts) < 3 {
			return ""
		}
		target := strings.ToLower(strings.TrimSpace(parts[2]))
		if strings.HasPrefix(target, "javascript:") || strings.HasPrefix(target, "data:") {
			return ""
		}
		return parts[1]
	})

	text = stripInvisibleAndControl(text)
	return normalizeMultilineWhitespace(text)
}

func stripInvisibleAndControl(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range input {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r >= 0x200B && r <= 0x200F:
			continue
		case r >= 0x202A && r <= 0x202E:
			continue
		case r >= 0x2066 && r <= 0x2069:
			continue
		case r == 0xFEFF:
			continue
		case unicode.IsControl(r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeMultilineWhitespace(input string) string {
	rawLines := strings.Split(input, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSpace(multiSpacePattern.ReplaceAllString(line, " "))
		lines = append(lines, line)
	}
	joined := strings.Join(lines, "\n")
	joined = multiNewlinePattern.ReplaceAllString(joined, "\n\n")
	return strings.TrimSpace(joined)
}

func normalizeSingleLine(input string) string {
	return strings.Join(strings.Fields(input), " ")
}

func stripMarkdownFormatting(input string) string {
	text := mdBoldItalicPattern.ReplaceAllString(input, "")
	text = mdInlineCodePattern.ReplaceAllString(text, "")
	text = mdHeadingPrefixPattern.ReplaceAllString(text, "")
	return strings.TrimSpace(text)
}

func cleanListItem(input string) string {
	text := sanitizeText(input)
	text = normalizeSingleLine(text)
	text = stripMarkdownFormatting(text)
	text = bulletPrefixPattern.ReplaceAllString(text, "")
	text = trailingPromoPattern.ReplaceAllString(text, "")
	return strings.TrimSpace(text)
}

func cleanAndDeduplicateList(items []string, seen map[string]bool) ([]string, int) {
	if len(items) == 0 {
		return nil, 0
	}
	cleaned := make([]string, 0, len(items))
	dups := 0
	for _, raw := range items {
		item := cleanListItem(raw)
		if item == "" || isPlaceholder(item) || isNoiseLine(item) {
			continue
		}
		key := normalizeForCompare(item)
		if key == "" {
			continue
		}
		if seen[key] {
			dups++
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, item)
	}
	if len(cleaned) == 0 {
		return nil, dups
	}
	return cleaned, dups
}

func cleanDescriptionForAI(raw string) string {
	text := sanitizeText(raw)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = stripMarkdownFormatting(line)
		line = bulletPrefixPattern.ReplaceAllString(line, "")
		line = strings.TrimSpace(line)
		if line == "" {
			if len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		}
		if isPlaceholder(line) || isNoiseLine(line) {
			continue
		}
		line = strings.TrimSpace(trailingPromoPattern.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		kept = append(kept, line)
	}
	result := strings.Join(kept, "\n")
	result = multiNewlinePattern.ReplaceAllString(result, "\n\n")
	return strings.TrimSpace(result)
}

func deduplicateDescription(desc, title, location string, seenStructured map[string]bool) (string, int) {
	if desc == "" {
		return "", 0
	}
	titleKey := normalizeForCompare(title)
	locationKey := normalizeForCompare(location)

	lines := strings.Split(desc, "\n")
	kept := make([]string, 0, len(lines))
	dups := 0

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		}
		key := normalizeForCompare(trimmed)
		if i == 0 && (key != "" && (key == locationKey || key == titleKey)) {
			dups++
			continue
		}
		if key != "" && seenStructured[key] {
			dups++
			continue
		}
		// Conservative sentence-level check only when a line has multiple sentences
		// and a specific sentence is an exact normalized match to a structured item.
		if len(seenStructured) > 0 && strings.Contains(trimmed, ". ") {
			filteredLine, sentenceDups := removeDuplicateSentences(trimmed, seenStructured)
			dups += sentenceDups
			if filteredLine == "" {
				continue
			}
			trimmed = filteredLine
		}
		kept = append(kept, trimmed)
	}

	// Remove trailing orphaned section headers (e.g., "Requisitos:" with nothing after).
	for len(kept) > 0 {
		last := strings.TrimSpace(kept[len(kept)-1])
		if last == "" || isOrphanedSectionHeader(last) {
			kept = kept[:len(kept)-1]
			continue
		}
		break
	}

	result := strings.Join(kept, "\n")
	result = multiNewlinePattern.ReplaceAllString(result, "\n\n")
	return strings.TrimSpace(result), dups
}

func removeDuplicateSentences(paragraph string, seenStructured map[string]bool) (string, int) {
	sentences := splitSentencesConservative(paragraph)
	if len(sentences) <= 1 {
		return paragraph, 0
	}
	kept := make([]string, 0, len(sentences))
	dups := 0
	for _, s := range sentences {
		key := normalizeForCompare(s)
		if len(strings.Fields(key)) >= 4 && seenStructured[key] {
			dups++
			continue
		}
		kept = append(kept, s)
	}
	return strings.TrimSpace(strings.Join(kept, " ")), dups
}

func splitSentencesConservative(text string) []string {
	var sentences []string
	start := 0
	for i := 0; i < len(text)-1; i++ {
		if (text[i] == '.' || text[i] == '!' || text[i] == ';') && text[i+1] == ' ' {
			part := strings.TrimSpace(text[start : i+1])
			if part != "" {
				sentences = append(sentences, part)
			}
			start = i + 2
		}
	}
	if tail := strings.TrimSpace(text[start:]); tail != "" {
		sentences = append(sentences, tail)
	}
	return sentences
}

func isOrphanedSectionHeader(line string) bool {
	if !strings.HasSuffix(line, ":") {
		return false
	}
	lower := strings.ToLower(strings.TrimSuffix(line, ":"))
	switch lower {
	case "requisitos", "requirements", "qualificações", "qualifications",
		"responsabilidades", "responsibilities", "atividades", "na sua rotina, você irá",
		"diferenciais", "differentials", "nice to have", "plus",
		"benefícios", "benefits", "o que oferecemos":
		return true
	default:
		return false
	}
}

func normalizeForCompare(input string) string {
	text := stripMarkdownFormatting(input)
	text = bulletPrefixPattern.ReplaceAllString(text, "")
	text = strings.ToLower(text)
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := true
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#':
			b.WriteRune(r)
			lastSpace = false
		case r == '-' || r == '/' || r == '.':
			// Keep intra-word symbols such as .net, ci/cd, full-stack, mid-level.
			if !lastSpace {
				b.WriteRune(r)
			}
		default:
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	out := strings.TrimSpace(b.String())
	// Trim trailing dots/slashes/hyphens on tokens.
	fields := strings.Fields(out)
	for i, f := range fields {
		fields[i] = strings.Trim(f, ".-/")
	}
	return strings.TrimSpace(strings.Join(fields, " "))
}

func isProtectedJobInfo(line string) bool {
	lower := strings.ToLower(line)
	return containsAny(lower,
		"pcd", "pessoa com deficiência", "pessoas com deficiência", "pessoas com deficiencia",
		"afirmativa", "diversidade", "inclusão", "inclusao", "lei de cotas", "8.213",
		"elegibilidade", "eligibility", "autorização de trabalho", "work authorization",
		"experiência", "experiencia", "experience", "anos", "years",
		"requisito", "requirement", "obrigatório", "obrigatorio", "desejável", "desejavel",
		"certificação", "certificacao", "certification", "graduação", "graduacao",
		"ensino superior", "idioma", "inglês", "ingles", "english", "espanhol",
		"salário", "salario", "salary", "benefício", "beneficio", "benefit",
		"presencial", "híbrido", "hibrido", "remoto", "remote", "hybrid", "onsite",
	)
}

func isNoiseLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || isProtectedJobInfo(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if copyrightPattern.MatchString(lower) {
		return true
	}
	// Only treat promotional/CTA/navigation lines as noise when they are short/medium standalone lines.
	if len(strings.Fields(lower)) > 16 {
		return false
	}
	noisePhrases := []string{
		"esperamos você neste time", "esperamos voce neste time",
		"venha fazer parte do nosso time", "venha trabalhar conosco",
		"join our team", "we look forward to hearing from you",
		"candidate-se agora", "candidate-se", "candidatar-se",
		"apply now", "apply for this job", "apply today",
		"inscreva-se agora", "quero me candidatar", "enviar currículo", "enviar curriculo",
		"compartilhe esta vaga", "compartilhar vaga", "compartilhar",
		"share this job", "share on linkedin", "share on twitter", "share via email",
		"vagas relacionadas", "vagas similares", "outras vagas", "outras oportunidades",
		"related jobs", "similar jobs", "see more jobs", "view all jobs",
		"política de privacidade", "politica de privacidade", "privacy policy",
		"política de cookies", "politica de cookies", "cookie policy", "aviso de privacidade",
		"aceitar cookies", "accept all cookies", "manage cookies",
		"skip to content", "skip to main content", "ir para o conteúdo", "ir para o conteudo",
		"voltar para vagas", "back to jobs", "back to search",
		"nome completo", "full name", "anexar currículo", "anexar curriculo",
		"upload resume", "upload cv", "submit application",
	}
	for _, phrase := range noisePhrases {
		if lower == phrase || strings.Trim(lower, ".!?:") == phrase || strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func normalizeLocation(value string) string {
	value = normalizeSingleLine(value)
	if value == "" || isPlaceholder(value) {
		return ""
	}
	value = commaSpacePattern.ReplaceAllString(value, ", ")
	value = strings.Trim(value, " ,;|-")
	return value
}

func normalizeWorkplaceTypeValue(value string) string {
	value = normalizeSingleLine(value)
	if value == "" || isPlaceholder(value) {
		return ""
	}
	if normalized := workplaceType(value); normalized != "" {
		return normalized
	}
	lower := strings.ToLower(value)
	if strings.Contains(lower, "home office") {
		return "Remote"
	}
	return value
}

func containsWordOrPhrase(lower string, terms ...string) bool {
	words := strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
	})
	for _, term := range terms {
		if strings.Contains(term, " ") || len(term) >= 4 {
			if strings.Contains(lower, term) {
				return true
			}
			continue
		}
		for _, w := range words {
			if w == term {
				return true
			}
		}
	}
	return false
}

func normalizeSeniorityValue(value string) string {
	value = normalizeSingleLine(value)
	if value == "" || isPlaceholder(value) {
		return ""
	}
	lower := strings.ToLower(value)
	switch {
	case containsWordOrPhrase(lower, "executive", "director", "diretor", "vp", "c-level", "head"):
		return "Executive"
	case containsWordOrPhrase(lower, "principal", "staff", "tech lead", "lead", "especialista", "specialist"):
		return "Lead"
	case containsWordOrPhrase(lower, "senior", "sênior", "sr.", "sr"):
		return "Senior"
	case containsWordOrPhrase(lower, "mid-level", "mid level", "pleno", "pl.", "pl"):
		return "Mid-level"
	case containsWordOrPhrase(lower, "junior", "júnior", "jr.", "jr"):
		return "Junior"
	case containsWordOrPhrase(lower, "entry-level", "entry level", "trainee", "intern", "estagiário", "estagiaria", "estágio", "estagio"):
		return "Entry-level"
	default:
		return value
	}
}

func normalizeEmploymentTypeValue(value string) string {
	value = normalizeSingleLine(value)
	if value == "" || isPlaceholder(value) {
		return ""
	}
	lower := strings.ToLower(value)
	switch {
	case containsWordOrPhrase(lower, "full_time", "full-time", "full time", "tempo integral", "efetivo", "clt"):
		return "Full-time"
	case containsWordOrPhrase(lower, "part_time", "part-time", "part time", "meio período", "meio periodo"):
		return "Part-time"
	case containsWordOrPhrase(lower, "contractor", "contract", "contrato", "pj", "pessoa jurídica", "pessoa juridica"):
		return "Contract"
	case containsWordOrPhrase(lower, "internship", "intern", "estágio", "estagio"):
		return "Internship"
	case containsWordOrPhrase(lower, "temporary", "temporário", "temporario", "temp"):
		return "Temporary"
	case containsWordOrPhrase(lower, "freelance", "freelancer"):
		return "Freelance"
	default:
		return value
	}
}
