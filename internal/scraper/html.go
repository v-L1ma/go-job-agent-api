package scraper

import (
	"html"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

var tagPattern = regexp.MustCompile(`<[^>]*>`)

func extractHTML(doc *goquery.Document) Job {
	var job Job
	job.Title = firstText(doc, "h1", "[itemprop='title']", "[data-testid*='job-title']", "[class*='job-title']")
	job.Company = firstText(doc,
		"[itemprop='hiringOrganization'] [itemprop='name']",
		"[itemprop='hiringOrganization']",
		"[data-testid*='company-name']",
		"[class*='company-name']",
		"[class*='employer-name']",
	)
	job.Description = firstText(doc,
		"[itemprop='description']",
		"[data-testid*='job-description']",
		"[class*='job-description']",
		"[id*='job-description']",
		"main article",
		"main",
	)
	job.Location = firstText(doc,
		"[itemprop='jobLocation']",
		"[data-testid*='job-location']",
		"[class*='job-location']",
		"[class*='location']",
	)
	job.WorkplaceType = workplaceType(firstText(doc,
		"[itemprop='jobLocationType']",
		"[data-testid*='workplace']",
		"[class*='workplace-type']",
	))

	doc.Find("h2, h3, h4").Each(func(_ int, heading *goquery.Selection) {
		label := strings.ToLower(strings.TrimSpace(heading.Text()))
		content := strings.TrimSpace(heading.Parent().Text())
		switch {
		case job.Requirements == nil && (strings.Contains(label, "requirement") || strings.Contains(label, "qualification")):
			job.Requirements = sectionItems(heading, content)
		case job.Responsibilities == nil && (strings.Contains(label, "responsibilit") || strings.Contains(label, "what you'll do")):
			job.Responsibilities = sectionItems(heading, content)
		case job.Benefits == nil && strings.Contains(label, "benefit"):
			job.Benefits = sectionItems(heading, content)
		}
	})
	return job
}

func sectionItems(heading *goquery.Selection, text string) []string {
	var items []string
	heading.Parent().Find("li").Each(func(_ int, item *goquery.Selection) {
		if value := strings.TrimSpace(item.Text()); value != "" {
			items = append(items, value)
		}
	})
	if len(items) > 0 {
		return items
	}
	return sectionLines(text, heading.Text())
}

func firstText(doc *goquery.Document, selectors ...string) string {
	for _, selector := range selectors {
		selection := doc.Find(selector).First()
		if selection.Length() == 0 {
			continue
		}
		text := strings.TrimSpace(selection.Text())
		if text != "" {
			return text
		}
	}
	return ""
}

func sectionLines(text, heading string) []string {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), strings.TrimSpace(heading)))
	lines := strings.Split(text, "\n")
	var items []string
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimLeft(line, "•-* \t"))
		if line != "" {
			items = append(items, line)
		}
	}
	if len(items) == 0 && text != "" {
		return []string{text}
	}
	return items
}

func cleanDescription(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "<") && strings.Contains(value, ">") {
		value = tagPattern.ReplaceAllString(value, " ")
	}
	value = html.UnescapeString(value)
	return strings.Join(strings.Fields(value), " ")
}
