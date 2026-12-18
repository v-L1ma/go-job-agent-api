package scraper

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func extractMetadata(doc *goquery.Document) Job {
	var job Job
	values := make(map[string]string)
	doc.Find("meta").Each(func(_ int, meta *goquery.Selection) {
		key, _ := meta.Attr("property")
		if key == "" {
			key, _ = meta.Attr("name")
		}
		if key == "" {
			key, _ = meta.Attr("itemprop")
		}
		content, _ := meta.Attr("content")
		if key != "" && content != "" {
			values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(content)
		}
	})

	job.Title = firstValue(values, "og:title", "twitter:title", "title", "job:title")
	job.Company = firstValue(values, "og:site_name", "company", "hiringorganization")
	job.Description = cleanDescription(firstValue(values, "og:description", "twitter:description", "description"))
	job.Location = firstValue(values, "job:location", "joblocation", "location")
	job.EmploymentType = firstValue(values, "job:employment_type", "employmenttype")
	job.PublishedAt = firstValue(values, "article:published_time", "dateposted")
	job.ExpiresAt = firstValue(values, "job:valid_through", "validthrough")
	job.WorkplaceType = workplaceType(firstValue(values, "job:workplace_type", "workplacetype"))
	job.Currency = firstValue(values, "job:salary_currency", "salarycurrency")

	doc.Find("[itemprop]").Each(func(_ int, element *goquery.Selection) {
		prop, _ := element.Attr("itemprop")
		value := elementValue(element)
		switch strings.ToLower(strings.TrimSpace(prop)) {
		case "title", "name":
			if job.Title == "" {
				job.Title = value
			}
		case "description":
			if job.Description == "" {
				job.Description = cleanDescription(value)
			}
		case "hiringorganization":
			if job.Company == "" {
				job.Company = itempropValue(element, "name")
			}
		case "joblocation":
			if job.Location == "" {
				job.Location = itempropValue(element, "addressLocality", "addressRegion", "addressCountry")
				if job.Location == "" {
					job.Location = value
				}
			}
		case "employmenttype":
			if job.EmploymentType == "" {
				job.EmploymentType = value
			}
		case "dateposted":
			if job.PublishedAt == "" {
				job.PublishedAt = value
			}
		case "validthrough":
			if job.ExpiresAt == "" {
				job.ExpiresAt = value
			}
		case "joblocationtype":
			if job.WorkplaceType == "" {
				job.WorkplaceType = workplaceType(value)
			}
		case "baseSalary":
			if job.Currency == "" {
				job.Currency, _ = element.Attr("currency")
			}
		case "minvalue":
			if job.SalaryMin == nil {
				job.SalaryMin = numberPointer(value)
			}
		case "maxvalue":
			if job.SalaryMax == nil {
				job.SalaryMax = numberPointer(value)
			}
		case "pricecurrency", "salarycurrency":
			if job.Currency == "" {
				job.Currency = value
			}
		}
	})
	return job
}

func firstValue(values map[string]string, keys ...string) string {
	for _, key := range keys {
		if values[key] != "" {
			return values[key]
		}
	}
	return ""
}

func elementValue(element *goquery.Selection) string {
	for _, attribute := range []string{"content", "datetime", "value"} {
		if value, ok := element.Attr(attribute); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return strings.TrimSpace(element.Text())
}

func itempropValue(element *goquery.Selection, properties ...string) string {
	for _, property := range properties {
		if value := strings.TrimSpace(element.Find(`[itemprop="` + property + `"]`).First().Text()); value != "" {
			return value
		}
	}
	return ""
}
