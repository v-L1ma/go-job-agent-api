package scraper

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gmtext "github.com/yuin/goldmark/text"
)

type markdownBlock struct {
	kind    string
	heading string
	level   int
	text    string
	items   []string
	links   []string
}

func extractMarkdownJob(markdown, sourceURL string) (Job, map[string]string, []string) {
	source := []byte(markdown)
	document := goldmark.New().Parser().Parse(gmtext.NewReader(source))
	blocks := markdownBlocks(document, source)
	job := Job{SourceURL: sourceURL, ExternalIDs: identifiersFromURL(sourceURL)}
	if len(job.ExternalIDs) > 0 {
		job.ExternalID = job.ExternalIDs[0]
	}
	sources := map[string]string{"source_url": "input"}
	if job.ExternalID != "" {
		sources["external_id"] = "url"
		sources["external_ids"] = "url"
	}
	titleIndex := -1
	for index, block := range blocks {
		if block.kind != "heading" || isMarkdownContentBoundary(block.heading) ||
			markdownSectionKind(block.heading) != "other" ||
			isIgnoredMarkdownHeading(block.heading) ||
			!isSpecificJobTitle(block.heading, "") {
			continue
		}
		job.Title = block.heading
		sources["title"] = "jina_markdown"
		titleIndex = index
		break
	}

	for _, block := range blocks {
		if block.kind == "heading" && isMarkdownContentBoundary(block.heading) {
			break
		}
		if id := externalIDFromText(block.text); id != "" {
			job.ExternalIDs = appendUnique(job.ExternalIDs, id)
			sources["external_ids"] = "jina_markdown"
			if job.ExternalID == "" {
				job.ExternalID = id
				sources["external_id"] = "jina_markdown"
			}
		}
		for _, link := range block.links {
			linkText := strings.ToLower(block.text + " " + link)
			if !containsAny(linkText, "apply", "application", "candidatar", "inscrever") {
				continue
			}
			ids := identifiersFromURL(link)
			job.ExternalIDs = appendUnique(job.ExternalIDs, ids...)
			if len(ids) > 0 {
				sources["external_ids"] = "jina_markdown"
				if job.ExternalID == "" {
					job.ExternalID = ids[0]
					sources["external_id"] = "jina_markdown"
				}
			}
		}
	}

	var inferred []string
	var description []string
	section := "description"
	for index, block := range blocks {
		if index <= titleIndex {
			continue
		}
		if block.kind == "heading" {
			if isMarkdownContentBoundary(block.heading) {
				break
			}
			if strings.EqualFold(strings.TrimSpace(block.heading), strings.TrimSpace(job.Title)) {
				continue
			}
			if kind := markdownSectionKind(block.heading); kind != "other" {
				section = kind
			} else if isIgnoredMarkdownHeading(block.heading) {
				break
			} else {
				section = "description"
			}
			continue
		}

		text := strings.TrimSpace(block.text)
		if text != "" {
			if id := externalIDFromText(text); id != "" {
				job.ExternalIDs = appendUnique(job.ExternalIDs, id)
				if job.ExternalID == "" {
					job.ExternalID = id
					sources["external_id"] = "jina_markdown"
				}
				sources["external_ids"] = "jina_markdown"
			}
			if kind, ok := standaloneMarkdownSection(text); ok {
				section = kind
				continue
			}
			parseMarkdownFields(text, &job, sources)
			if job.Location == "" && looksLikeLocation(text) {
				job.Location = text
				sources["location"] = "jina_markdown"
			}
			if workplace := workplaceType(text); workplace != "" {
				job.WorkplaceType = workplace
				sources["workplace_type"] = "jina_markdown"
				if len(strings.Fields(text)) <= 8 {
					continue
				}
			}
			if !isIrrelevantMarkdownText(text) && !hasInstitutionalIntroduction(text) {
				description = append(description, text)
				switch section {
				case "responsibilities":
					job.Responsibilities = append(job.Responsibilities, text)
				case "requirements":
					job.Requirements = append(job.Requirements, text)
				case "differentials":
					job.Differentials = append(job.Differentials, text)
				case "benefits":
					job.Benefits = append(job.Benefits, text)
				}
			}
		}
		for _, link := range block.links {
			linkText := strings.ToLower(block.text + " " + link)
			if !containsAny(linkText, "apply", "application", "candidatar", "inscrever") {
				continue
			}
			ids := identifiersFromURL(link)
			if len(ids) > 0 {
				job.ExternalIDs = appendUnique(job.ExternalIDs, ids...)
				if job.ExternalID == "" {
					job.ExternalID = ids[0]
					sources["external_id"] = "jina_markdown"
				}
				sources["external_ids"] = "jina_markdown"
			}
		}
		if len(block.items) == 0 {
			continue
		}
		items := markdownItems(block.items)
		if len(items) == 0 {
			continue
		}
		for _, item := range items {
			if id := externalIDFromText(item); id != "" {
				job.ExternalIDs = appendUnique(job.ExternalIDs, id)
			}
		}
		description = append(description, items...)
		switch section {
		case "requirements":
			job.Requirements = append(job.Requirements, items...)
		case "responsibilities":
			job.Responsibilities = append(job.Responsibilities, items...)
		case "differentials":
			job.Differentials = append(job.Differentials, items...)
		case "benefits":
			job.Benefits = append(job.Benefits, items...)
		default:
			job.Responsibilities = append(job.Responsibilities, items...)
		}
	}
	job.Description = strings.Join(uniqueStrings(description), "\n\n")
	if job.Description != "" {
		sources["description"] = "jina_markdown"
	}
	if job.Seniority == "" {
		if level := seniorityFromText(job.Title); level != "" {
			job.Seniority = level
			sources["seniority"] = "inferred"
			inferred = append(inferred, "seniority")
		}
	}
	if job.ExternalID == "" && len(job.ExternalIDs) > 0 {
		job.ExternalID = job.ExternalIDs[0]
	}
	if len(job.ExternalIDs) > 0 && sources["external_ids"] == "" {
		sources["external_ids"] = "url"
	}
	if len(job.Responsibilities) > 0 {
		sources["responsibilities"] = "jina_markdown"
	}
	if len(job.Requirements) > 0 {
		sources["requirements"] = "jina_markdown"
	}
	if len(job.Differentials) > 0 {
		sources["differentials"] = "jina_markdown"
	}
	if len(job.Benefits) > 0 {
		sources["benefits"] = "jina_markdown"
	}
	return job, sources, inferred
}

func looksLikeLocation(value string) bool {
	value = strings.TrimSpace(value)
	return strings.Count(value, ",") >= 1 && len(strings.Fields(value)) <= 8 &&
		!strings.ContainsAny(value, ".!?")
}

func standaloneMarkdownSection(text string) (string, bool) {
	value := strings.TrimSpace(strings.Trim(text, "*_"))
	if label, content, found := strings.Cut(value, ":"); found {
		if strings.TrimSpace(content) != "" {
			return "", false
		}
		value = strings.TrimSpace(label)
	}
	kind := markdownSectionKind(value)
	return kind, kind != "other" && len(strings.Fields(value)) <= 12
}

func markdownBlocks(document ast.Node, source []byte) []markdownBlock {
	var blocks []markdownBlock
	for node := document.FirstChild(); node != nil; node = node.NextSibling() {
		switch block := node.(type) {
		case *ast.Heading:
			blocks = append(blocks, markdownBlock{
				kind: "heading", heading: markdownNodeText(block, source), level: block.Level,
			})
		case *ast.Paragraph:
			blocks = append(blocks, markdownBlock{
				kind: "paragraph", text: markdownNodeText(block, source), links: markdownLinks(block),
			})
		case *ast.List:
			blocks = append(blocks, markdownBlock{
				kind: "list", items: markdownListItems(block, source), links: markdownLinks(block),
			})
		case *ast.Blockquote:
			blocks = append(blocks, markdownBlock{
				kind: "paragraph", text: markdownNodeText(block, source), links: markdownLinks(block),
			})
		}
	}
	return blocks
}

func markdownLinks(node ast.Node) []string {
	var links []string
	_ = ast.Walk(node, func(current ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if link, ok := current.(*ast.Link); ok {
				links = append(links, string(link.Destination))
			}
		}
		return ast.WalkContinue, nil
	})
	return links
}

func parseMarkdownFields(text string, job *Job, sources map[string]string) {
	for _, line := range strings.Split(text, "\n") {
		for _, field := range []struct {
			name   string
			target *string
			labels []string
		}{
			{"title", &job.Title, []string{"job title", "position", "role", "cargo", "título da vaga", "titulo da vaga"}},
			{"company", &job.Company, []string{"company", "employer", "empresa", "contratante"}},
			{"location", &job.Location, []string{"location", "localização", "localizacao", "cidade"}},
			{"seniority", &job.Seniority, []string{"seniority", "level", "senioridade", "nível", "nivel"}},
		} {
			if value, ok := markdownLabelValue(line, field.labels...); ok && *field.target == "" {
				*field.target = value
				sources[field.name] = "jina_markdown"
			}
		}
		if value, ok := markdownLabelValue(line, "workplace", "workplace type", "work model", "work mode", "modality", "modalidade", "modelo de trabalho"); ok {
			if kind := workplaceType(value); kind != "" {
				job.WorkplaceType = kind
				sources["workplace_type"] = "jina_markdown"
			}
		}
	}
}

func isMarkdownContentBoundary(heading string) bool {
	text := strings.ToLower(strings.TrimSpace(heading))
	return containsAny(text,
		"similar jobs", "related jobs", "related positions", "similar roles",
		"vagas similares", "vagas relacionadas", "posições relacionadas",
		"other opportunities", "about the company", "sobre a empresa", "quem somos",
		"application form", "apply now", "candidatura", "privacy policy",
		"about us", "our company",
	)
}

var labeledExternalID = regexp.MustCompile(`(?i)\b(?:id\s+(?:da\s+)?(?:vaga|job)|(?:job|vaga)\s+id)\s*[:#-]?\s*([a-z0-9][a-z0-9-]{2,})`)

func externalIDFromText(text string) string {
	match := labeledExternalID.FindStringSubmatch(text)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

var numericIdentifier = regexp.MustCompile(`^\d+$`)
var alphaNumericIdentifier = regexp.MustCompile(`^[a-z0-9_-]*\d[a-z0-9_-]*$`)
var uuidIdentifier = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func identifiersFromURL(rawURL string) []string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	var ids []string
	for _, segment := range strings.Split(strings.Trim(parsed.Path, "/"), "/") {
		if isIdentifierCandidate(segment) {
			ids = appendUnique(ids, segment)
		}
	}
	for _, pair := range strings.Split(parsed.RawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key, _ = url.QueryUnescape(key)
		value, _ = url.QueryUnescape(value)
		switch strings.ToLower(key) {
		case "id", "jobid", "job_id", "job-id", "vacancyid", "vacancy_id",
			"positionid", "position_id", "pid", "reqid", "requisitionid":
			if isIdentifierCandidate(value) || alphaNumericIdentifier.MatchString(strings.ToLower(value)) {
				ids = appendUnique(ids, value)
			}
		}
	}
	return ids
}

func isIdentifierCandidate(value string) bool {
	value = strings.TrimSpace(value)
	return numericIdentifier.MatchString(value) || uuidIdentifier.MatchString(value)
}

func markdownNodeText(node ast.Node, source []byte) string {
	var parts []string
	var visit func(ast.Node)
	visit = func(current ast.Node) {
		if text, ok := current.(*ast.Text); ok {
			parts = append(parts, string(text.Segment.Value(source)))
			if text.SoftLineBreak() || text.HardLineBreak() {
				parts = append(parts, "\n")
			}
			return
		}
		if value, ok := current.(*ast.String); ok {
			parts = append(parts, string(value.Value))
			return
		}
		for child := current.FirstChild(); child != nil; child = child.NextSibling() {
			visit(child)
		}
	}
	visit(node)
	lines := strings.Split(strings.Join(parts, " "), "\n")
	for index, line := range lines {
		lines[index] = strings.Join(strings.Fields(line), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func markdownListItems(list *ast.List, source []byte) []string {
	var items []string
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		if text := markdownNodeText(item, source); text != "" && !isIrrelevantMarkdownText(text) {
			items = append(items, text)
		}
	}
	return items
}

func markdownSectionKind(heading string) string {
	text := strings.ToLower(strings.TrimSpace(heading))
	switch {
	case containsAny(text, "responsibilit", "what you'll do", "what you will do", "atribuiç", "atribuic", "responsabilidade", "desafio", "duties", "day-to-day", "daily activities", "atividades", "na sua rotina", "your routine"):
		return "responsibilities"
	case containsAny(text, "differential", "nice to have", "preferred", "bonus point", "diferenciais", "desejáveis", "desejaveis"):
		return "differentials"
	case containsAny(text, "requirement", "qualification", "must have", "what you bring", "what you need", "to apply", "requisit", "qualificaç", "qualificac", "experiência e conhecimentos", "experiencia e conhecimentos", "o que precisa", "para se candidatar", "skills and experience"):
		return "requirements"
	case containsAny(text, "benefit", "perks", "benefícios", "beneficios", "vantagens"):
		return "benefits"
	case containsAny(text, "description", "about the role", "about the job", "role overview", "job overview", "descrição da vaga", "descricao da vaga", "sobre a vaga", "sobre o cargo"):
		return "description"
	case containsAny(text, "company", "employer", "empresa", "contratante"):
		return "company"
	case containsAny(text, "location", "localização", "localizacao", "work location") || containsWord(text, "cidade"):
		return "location"
	case containsAny(text, "workplace", "work model", "work mode", "modality", "modalidade", "modelo de trabalho"):
		return "workplace"
	case containsAny(text, "seniority", "senioridade", "experience level", "nível", "nivel"):
		return "seniority"
	default:
		return "other"
	}
}

func containsWord(text, word string) bool {
	for _, field := range strings.Fields(text) {
		field = strings.Trim(field, ".,:;!?()[]{}*_")
		if strings.EqualFold(field, word) {
			return true
		}
	}
	return false
}

func isMarkdownSectionHeading(heading string) bool {
	return markdownSectionKind(heading) != "other"
}

func isIgnoredMarkdownHeading(heading string) bool {
	text := strings.ToLower(strings.TrimSpace(heading))
	kind := markdownSectionKind(text)
	if kind == "description" {
		return false
	}
	return containsAny(text,
		"about us", "about the company", "our company", "sobre a empresa", "quem somos",
		"privacy", "cookie", "navigation", "menu", "share", "compartilhar",
		"application form", "apply now", "candidatura", "formulário", "formulario",
		"personal information", "personal data", "dados pessoais", "captcha",
		"footer", "contact us", "contato",
	) || (kind == "other" && (strings.HasPrefix(text, "about ") || strings.HasPrefix(text, "sobre ")))
}

func isJinaMetadataLine(value string) bool {
	text := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(text, "title:") ||
		strings.HasPrefix(text, "url source:") ||
		strings.HasPrefix(text, "markdown content:")
}

func isIrrelevantMarkdownText(value string) bool {
	text := strings.ToLower(strings.TrimSpace(value))
	return text == "" || isJinaMetadataLine(text) || containsAny(text,
		"share this job", "share this page", "compartilhar vaga",
		"privacy policy", "cookie policy", "apply now", "candidatar-se",
		"apply for the job", "candidatar-me", "career site", "o melhor está chegando",
		"email address:", "phone number:", "telephone:", "date of birth:",
		"social security", "tax identification", "captcha",
	)
}

func markdownItems(content []string) []string {
	var items []string
	for _, value := range content {
		value = strings.TrimSpace(value)
		if value != "" && !isIrrelevantMarkdownText(value) &&
			!hasInstitutionalIntroduction(value) {
			items = append(items, value)
		}
	}
	return items
}

func markdownContent(content []string) string {
	return strings.Join(markdownItems(content), "\n\n")
}

func markdownLabelValue(line string, labels ...string) (string, bool) {
	line = strings.Trim(strings.TrimSpace(line), "*_ ")
	label, value, found := strings.Cut(line, ":")
	if !found {
		return "", false
	}
	label = strings.ToLower(strings.TrimSpace(label))
	for _, candidate := range labels {
		if label == candidate {
			return strings.TrimSpace(value), true
		}
	}
	return "", false
}

func firstShortContent(values []string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && len(strings.Fields(value)) <= 12 &&
			!hasInstitutionalIntroduction(value) && !isIrrelevantMarkdownText(value) {
			return value
		}
	}
	return ""
}

func isLikelyJobTitle(value string) bool {
	text := strings.ToLower(value)
	return containsAny(text,
		"engineer", "engineering", "developer", "analyst", "manager", "consultant",
		"specialist", "designer", "architect", "coordinator", "director", "intern",
		"software", "product", "sales", "associate", "lead", "principal",
		"engenheiro", "engenheira", "desenvolvedor", "desenvolvedora", "analista",
		"gerente", "consultor", "consultora", "especialista", "coordenador",
		"estagiário", "estagiaria", "estagiária",
	)
}

func seniorityFromText(title string) string {
	text := strings.ToLower(title)
	for _, level := range []struct {
		value string
		names []string
	}{
		{"Senior", []string{"senior", "sênior", "sr."}},
		{"Mid-level", []string{"mid-level", "mid level", "pleno"}},
		{"Junior", []string{"junior", "júnior", "jr."}},
		{"Entry-level", []string{"entry-level", "entry level", "trainee", "intern", "estagiário", "estagiária"}},
		{"Lead", []string{"principal", "lead", "staff"}},
	} {
		for _, name := range level.names {
			if strings.Contains(text, name) {
				return level.value
			}
		}
	}
	return ""
}

func identifierFromURL(rawURL string) string {
	ids := identifiersFromURL(rawURL)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}
