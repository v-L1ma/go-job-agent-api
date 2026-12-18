package scraper

import (
	"encoding/json"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func extractHydration(doc *goquery.Document) ([]Job, bool, []string) {
	var jobs []Job
	found := false
	var limitations []string

	doc.Find("script:not([src])").Each(func(_ int, script *goquery.Selection) {
		jobsBeforeScript := len(jobs)
		text := strings.TrimSpace(script.Text())
		if text == "" {
			return
		}
		marked := hasHydrationMarker(text, script)
		if marked {
			found = true
		}

		parsedAny := false
		for _, candidate := range jsonCandidates(text) {
			var data interface{}
			decoder := json.NewDecoder(strings.NewReader(candidate))
			decoder.UseNumber()
			if err := decoder.Decode(&data); err != nil {
				continue
			}
			parsedAny = true
			jobs = append(jobs, findHydrationJobs(data)...)
		}
		if marked && !parsedAny {
			limitations = append(limitations, "recognized hydration script could not be decoded as JSON; JavaScript was not executed")
		}
		if strings.Contains(strings.ToLower(text), "self.__next_f.push") && len(jobs) == jobsBeforeScript {
			limitations = append(limitations, "Next.js flight payload was not interpretable as job data without executing JavaScript")
		}
	})
	return jobs, found, limitations
}

func hasHydrationMarker(text string, script *goquery.Selection) bool {
	scriptType, _ := script.Attr("type")
	if strings.EqualFold(strings.TrimSpace(scriptType), "application/ld+json") {
		return false
	}
	id, _ := script.Attr("id")
	combined := strings.ToLower(id + " " + text)
	for _, marker := range []string{
		"__next_data__", "self.__next_f.push", "__nuxt__", "__initial_state__",
		"__apollo_state__", "__initialstate__", "__data__", "window.__",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return (strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) &&
		!strings.Contains(strings.ToLower(text), `"@type":"jobposting"`)
}

func jsonCandidates(text string) []string {
	var candidates []string
	inString, escaped := false, false
	var stack []rune
	start := -1
	for index, char := range text {
		if start < 0 {
			if char == '{' || char == '[' {
				start = index
				stack = append(stack, char)
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
			} else if char == '\\' {
				escaped = true
			} else if char == '"' {
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '{', '[':
			stack = append(stack, char)
		case '}', ']':
			if len(stack) == 0 {
				start = -1
				continue
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				candidates = append(candidates, text[start:index+1])
				start = -1
				if len(candidates) >= 100 {
					return candidates
				}
			}
		}
	}
	return candidates
}

func findHydrationJobs(value interface{}) []Job {
	var jobs []Job
	switch item := value.(type) {
	case []interface{}:
		for _, child := range item {
			jobs = append(jobs, findHydrationJobs(child)...)
		}
	case map[string]interface{}:
		if hasType(item["@type"], "JobPosting") {
			job := jobFromMap(item)
			if hasJobData(job) {
				jobs = append(jobs, job)
			}
		} else {
			job := jobFromMap(item)
			if isJobLike(item, job) {
				jobs = append(jobs, job)
			}
		}
		for _, child := range item {
			jobs = append(jobs, findHydrationJobs(child)...)
		}
	case string:
		trimmed := strings.TrimSpace(item)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var nested interface{}
			if err := json.Unmarshal([]byte(trimmed), &nested); err == nil {
				jobs = append(jobs, findHydrationJobs(nested)...)
			}
		}
	}
	return jobs
}

func isJobLike(data map[string]interface{}, job Job) bool {
	if job.Title == "" || !hasJobData(job) {
		return false
	}
	hasJobSpecificKey := false
	for key := range data {
		switch strings.ToLower(key) {
		case "jobdescription", "employmenttype", "joblocation", "jobtitle", "workplacetype",
			"salary", "responsibilities", "qualifications", "requirements", "jobbenefits":
			hasJobSpecificKey = true
		}
	}
	if hasJobSpecificKey {
		return true
	}
	description := strings.ToLower(mapText(data, "description"))
	return mapText(data, "company", "companyName", "employerName") != "" &&
		len([]rune(description)) >= 10 &&
		(containsAny(description, "role", "position", "job", "vacancy", "vaga", "cargo") ||
			hasJobDescriptionLanguage(description))
}
