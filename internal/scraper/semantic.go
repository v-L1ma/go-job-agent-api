package scraper

import (
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
)

func hasSemanticJobEvidence(doc *goquery.Document, _ string, jsonLDJobs, hydrationJobs []Job) bool {
	for _, job := range append(append([]Job(nil), jsonLDJobs...), hydrationJobs...) {
		if isSpecificJobTitle(job.Title, job.Company) ||
			isRelevantJobDescription(job.Description, "structured") {
			return true
		}
	}

	for _, candidate := range []struct {
		job    Job
		source string
	}{
		{extractMetadata(doc), "metadata"},
		{extractHTML(doc), "html"},
	} {
		if isRelevantJobDescription(candidate.job.Description, candidate.source) ||
			(candidate.source != "metadata" && isSpecificJobTitle(candidate.job.Title, candidate.job.Company)) {
			return true
		}
	}
	return false
}

func hasJobDescriptionLanguage(text string) bool {
	for _, marker := range []string{
		"job description", "job opportunity", "responsibilities", "requirements",
		"qualifications", "what you'll do", "what you will do", "we are looking for",
		"we're looking for", "join our team", "join our engineering", "we are hiring",
		"we seek", "hiring for", "hiring a", "about the role", "in this role",
		"apply for this job", "descrição da vaga", "descricao da vaga",
		"responsabilidades", "requisitos", "qualificações", "qualificacoes",
		"estamos em busca", "sobre a vaga", "sobre o cargo", "atribuições",
		"atribuicoes", "candidatar-se", "actual role", "the role", "this role",
		"position involves", "you will", "you'll", "build ", "design ",
		"develop ", "maintain ", "operate ", "work on ", "create ",
		"responsible for", "contribute to", "construir ", "desenvolver ",
		"projetar ", "manter ", "atuar ", "participar ", "responsável por",
		"responsavel por",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func isInstitutionalDescription(value string) bool {
	text := strings.ToLower(strings.Join(strings.Fields(value), " "))
	if hasInstitutionalIntroduction(text) {
		return true
	}
	return utf8.RuneCountInString(text) < 100 && !hasJobDescriptionLanguage(text)
}

func isRelevantJobDescription(value, source string) bool {
	text := strings.TrimSpace(strings.Join(strings.Fields(value), " "))
	if text == "" || isPlaceholder(text) || hasInstitutionalIntroduction(text) {
		return false
	}
	if isInstitutionalDescription(text) {
		return false
	}
	minimumLength := 20
	if strings.Contains(source, "json_ld") || strings.Contains(source, "hydration") ||
		source == "structured" {
		minimumLength = 12
	}
	if utf8.RuneCountInString(text) < minimumLength {
		return false
	}
	if source == "metadata" && !hasJobDescriptionLanguage(strings.ToLower(text)) {
		return false
	}
	return true
}

func isPlaceholder(value string) bool {
	text := strings.ToLower(strings.TrimSpace(value))
	return text == "" || containsAny(text,
		"lorem ipsum", "placeholder", "skeleton", "loading...", "carregando...",
		"job title", "position title", "your title", "tbd", "n/a", "not specified",
	) || text == "loading" || text == "carregando" || text == "..."
}

func hasInstitutionalIntroduction(value string) bool {
	text := strings.ToLower(strings.Join(strings.Fields(value), " "))
	for _, prefix := range []string{
		"sobre ", "about us", "about our company", "who we are",
		"quem somos", "conheça a empresa", "conheca a empresa",
		"explore career opportunities", "explore job opportunities",
		"welcome to our company", "welcome to our careers",
	} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return containsAny(text,
		"our mission", "our vision", "our values", "company overview",
		"headquartered in", "founded in", "we are a global leader",
		"we are one of the largest", "somos uma empresa", "nossa missão",
		"nossa missao", "nossos valores", "maior banco da", "marca mais valiosa",
		"líder no mercado", "lider no mercado",
		"buscamos pessoas que queiram gerar impactos", "impulsionamos talentos",
		"nosso propósito", "nosso proposito", "talentos que preparamos",
		"talents we recruit", "our purpose", "our growth",
	)
}

func validateJobSemantics(job *Job, sources map[string]string, semanticEvidence bool) []string {
	var rejected []string
	if !semanticEvidence {
		for field, source := range sources {
			if source == "metadata" || source == "html" {
				clearJobField(job, field)
				delete(sources, field)
				rejected = append(rejected, field)
			}
		}
	}

	if job.Title != "" && !isSpecificJobTitle(job.Title, job.Company) {
		job.Title = ""
		delete(sources, "title")
		rejected = append(rejected, "title")
	}

	descriptionSource := sources["description"]
	if job.Description != "" && !isRelevantJobDescription(job.Description, descriptionSource) {
		if description := strings.Join(job.Responsibilities, " "); description != "" &&
			isRelevantJobDescription(description, "structured") {
			job.Description = description
			if source := sources["responsibilities"]; source != "" {
				sources["description"] = source
			}
		} else {
			job.Description = ""
			delete(sources, "description")
			rejected = append(rejected, "description")
		}
	}

	for _, field := range []struct {
		name   string
		values *[]string
	}{
		{"requirements", &job.Requirements},
		{"responsibilities", &job.Responsibilities},
		{"differentials", &job.Differentials},
		{"benefits", &job.Benefits},
	} {
		valid, removed := filterValidJobItems(*field.values)
		*field.values = valid
		if removed {
			rejected = append(rejected, field.name)
		}
		if len(valid) == 0 {
			delete(sources, field.name)
		}
	}
	return appendUnique(nil, rejected...)
}

func filterValidJobItems(items []string) ([]string, bool) {
	var valid []string
	removed := false
	for _, item := range items {
		value := strings.TrimSpace(item)
		if value == "" || isPlaceholder(value) || hasInstitutionalIntroduction(value) ||
			isIrrelevantMarkdownText(value) {
			removed = true
			continue
		}
		valid = appendUnique(valid, value)
	}
	if len(valid) < len(items) {
		removed = true
	}
	return valid, removed
}

func clearJobField(job *Job, field string) {
	switch field {
	case "title":
		job.Title = ""
	case "company":
		job.Company = ""
	case "description":
		job.Description = ""
	case "location":
		job.Location = ""
	case "workplace_type":
		job.WorkplaceType = ""
	case "employment_type":
		job.EmploymentType = ""
	case "seniority":
		job.Seniority = ""
	case "salary_min":
		job.SalaryMin = nil
	case "salary_max":
		job.SalaryMax = nil
	case "currency":
		job.Currency = ""
	case "requirements":
		job.Requirements = nil
	case "responsibilities":
		job.Responsibilities = nil
	case "benefits":
		job.Benefits = nil
	case "published_at":
		job.PublishedAt = ""
	case "expires_at":
		job.ExpiresAt = ""
	case "external_id":
		job.ExternalID = ""
	case "external_ids":
		job.ExternalIDs = nil
	}
}

func pruneExtractionMethods(methods []string, sources map[string]string) []string {
	used := make(map[string]bool)
	for _, source := range sources {
		for _, method := range strings.Split(source, "+") {
			used[method] = true
		}
	}
	var kept []string
	for _, method := range methods {
		if used[method] {
			kept = append(kept, method)
		}
	}
	return kept
}
