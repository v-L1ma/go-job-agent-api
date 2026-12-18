package scraper

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func extractJSONLD(doc *goquery.Document) ([]Job, bool, []string) {
	var jobs []Job
	found := false
	var limitations []string

	doc.Find(`script[type="application/ld+json"]`).Each(func(_ int, script *goquery.Selection) {
		found = true
		var data interface{}
		decoder := json.NewDecoder(strings.NewReader(script.Text()))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			limitations = append(limitations, fmt.Sprintf("JSON-LD parse failed: %v", err))
			return
		}
		jobs = append(jobs, findJSONLDJobs(data)...)
	})
	return jobs, found, limitations
}

func findJSONLDJobs(value interface{}) []Job {
	var jobs []Job
	switch item := value.(type) {
	case []interface{}:
		for _, child := range item {
			jobs = append(jobs, findJSONLDJobs(child)...)
		}
	case map[string]interface{}:
		if hasType(item["@type"], "JobPosting") {
			job := jobFromMap(item)
			if hasJobData(job) {
				jobs = append(jobs, job)
			}
		}
		for _, child := range item {
			jobs = append(jobs, findJSONLDJobs(child)...)
		}
	}
	return jobs
}

func hasType(value interface{}, expected string) bool {
	switch typed := value.(type) {
	case string:
		return strings.EqualFold(typed, expected) || strings.HasSuffix(strings.TrimRight(typed, "/"), "/"+expected)
	case []interface{}:
		for _, child := range typed {
			if hasType(child, expected) {
				return true
			}
		}
	}
	return false
}

func jobFromMap(data map[string]interface{}) Job {
	var job Job
	job.Title = mapText(data, "title", "name")
	job.Description = cleanDescription(mapText(data, "description"))
	job.ExternalIDs = structuredIdentifiers(data)
	if len(job.ExternalIDs) > 0 {
		job.ExternalID = job.ExternalIDs[0]
	} else {
		job.ExternalID = mapText(data, "identifier", "value", "id", "code")
	}
	if job.ExternalID != "" {
		job.ExternalIDs = appendUnique(job.ExternalIDs, job.ExternalID)
	}
	job.PublishedAt = mapText(data, "datePosted")
	job.ExpiresAt = mapText(data, "validThrough")
	job.EmploymentType = mapText(data, "employmentType")
	job.Seniority = mapText(data, "experienceRequirements", "experienceLevel")
	job.Location = locationText(data["jobLocation"])
	if job.Location == "" {
		job.Location = mapText(data, "addressLine", "addressCity", "location")
	}
	job.WorkplaceType = workplaceType(mapText(data, "jobLocationType", "workplaceType"))

	organization, _ := data["hiringOrganization"].(map[string]interface{})
	job.Company = mapText(organization, "name")
	if job.Company == "" {
		job.Company = mapText(data, "companyName", "employerName", "company", "careerPage")
	}
	if job.Location == "" {
		job.Location = mapText(data, "jobLocation")
	}

	if salary, ok := data["baseSalary"].(map[string]interface{}); ok {
		job.Currency = mapText(salary, "currency")
		value, _ := salary["value"].(map[string]interface{})
		if value == nil {
			value = salary
		}
		job.SalaryMin = numberPointer(value["minValue"])
		job.SalaryMax = numberPointer(value["maxValue"])
		if job.SalaryMin == nil && job.SalaryMax == nil {
			if amount := numberPointer(value["value"]); amount != nil {
				job.SalaryMin, job.SalaryMax = amount, amount
			}
		}
	}

	job.Requirements = stringList(data["qualifications"])
	if len(job.Requirements) == 0 {
		job.Requirements = stringList(data["skills"])
	}
	job.Responsibilities = stringList(data["responsibilities"])
	if isInstitutionalDescription(job.Description) && len(job.Responsibilities) > 0 {
		responsibilities := strings.Join(job.Responsibilities, " ")
		if hasJobDescriptionLanguage(strings.ToLower(responsibilities)) {
			job.Description = responsibilities
		}
	}
	if len(job.Requirements) == 0 {
		job.Requirements = stringList(data["prerequisites"])
	}
	job.Benefits = stringList(data["jobBenefits"])
	return job
}

func structuredIdentifiers(data map[string]interface{}) []string {
	var ids []string
	for _, wanted := range []string{"identifier", "id", "value", "code"} {
		for actual, value := range data {
			if strings.EqualFold(actual, wanted) {
				ids = appendUnique(ids, identifierValues(value)...)
			}
		}
	}
	return ids
}

func identifierValues(value interface{}) []string {
	switch typed := value.(type) {
	case string:
		value := strings.TrimSpace(typed)
		if value != "" {
			return []string{value}
		}
	case json.Number:
		return []string{string(typed)}
	case []interface{}:
		var values []string
		for _, item := range typed {
			values = appendUnique(values, identifierValues(item)...)
		}
		return values
	case map[string]interface{}:
		var values []string
		for _, key := range []string{"value", "identifier", "id", "code"} {
			values = appendUnique(values, identifierValues(dataValue(typed, key))...)
		}
		return values
	}
	return nil
}

func dataValue(data map[string]interface{}, key string) interface{} {
	for actual, value := range data {
		if strings.EqualFold(actual, key) {
			return value
		}
	}
	return nil
}

func mapText(data map[string]interface{}, keys ...string) string {
	if data == nil {
		return ""
	}
	for _, key := range keys {
		for actual, value := range data {
			if strings.EqualFold(actual, key) {
				if text := valueText(value); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func valueText(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case json.Number:
		return string(typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	case map[string]interface{}:
		return mapText(typed, "name", "value", "text", "addressLocality")
	case []interface{}:
		var parts []string
		for _, item := range typed {
			if text := valueText(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

func locationText(value interface{}) string {
	switch typed := value.(type) {
	case []interface{}:
		var locations []string
		for _, item := range typed {
			if text := locationText(item); text != "" {
				locations = append(locations, text)
			}
		}
		return strings.Join(locations, "; ")
	case map[string]interface{}:
		address, _ := typed["address"].(map[string]interface{})
		parts := []string{
			mapText(address, "addressLocality"),
			mapText(address, "addressRegion"),
			mapText(address, "addressCountry"),
		}
		var present []string
		for _, part := range parts {
			if part != "" {
				present = append(present, part)
			}
		}
		return strings.Join(present, ", ")
	default:
		return valueText(value)
	}
}

func numberPointer(value interface{}) *float64 {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		if err == nil {
			return &number
		}
	case float64:
		return &typed
	case string:
		number, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil {
			return &number
		}
	}
	return nil
}

func stringList(value interface{}) []string {
	switch typed := value.(type) {
	case string:
		if text := cleanDescription(typed); text != "" {
			return []string{text}
		}
	case []interface{}:
		var values []string
		for _, item := range typed {
			values = append(values, stringList(item)...)
		}
		return values
	case map[string]interface{}:
		if text := mapText(typed, "name", "value", "description"); text != "" {
			return []string{text}
		}
	}
	return nil
}

func workplaceType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	switch {
	case strings.Contains(value, "remote"), strings.Contains(value, "telecommute"), strings.Contains(value, "remoto"):
		return "Remote"
	case strings.Contains(value, "hybrid"), strings.Contains(value, "híbrido"), strings.Contains(value, "hibrido"):
		return "Hybrid"
	case strings.Contains(value, "onsite"), strings.Contains(value, "on-site"), strings.Contains(value, "on site"), strings.Contains(value, "presencial"):
		return "Onsite"
	default:
		return ""
	}
}
