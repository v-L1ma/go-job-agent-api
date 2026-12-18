package scraper

import (
	"strings"

	"github.com/PuerkitoBio/goquery"
)

type csrAssessment struct {
	required   bool
	confidence string
	reasons    []string
}

func assessClientSideRendering(doc *goquery.Document, job Job, hasJSONLDJob, hasHydrationJob bool) csrAssessment {
	var reasons []string
	emptyContainerCount := 0
	for _, selector := range []string{"#root", "#app", "#__next"} {
		if appContainerIsEmpty(doc, selector) {
			emptyContainerCount++
			reasons = append(reasons, "empty application container: "+selector)
		}
	}

	skeleton := hasLoadingSkeleton(doc)
	if skeleton {
		reasons = append(reasons, "loading skeleton or placeholder detected")
	}
	ariaBusy := doc.Find(`[aria-busy="true"]`).Length() > 0
	if ariaBusy {
		reasons = append(reasons, `element with aria-busy="true" detected`)
	}
	noscriptRequiresJS := noscriptRequestsJavaScript(doc)
	if noscriptRequiresJS {
		reasons = append(reasons, "noscript message requests JavaScript")
	}
	bundles := hasExternalJavaScriptBundle(doc)
	if bundles {
		reasons = append(reasons, "external JavaScript bundle referenced")
	}

	titleMissing := strings.TrimSpace(job.Title) == ""
	descriptionMissing := strings.TrimSpace(job.Description) == ""
	if titleMissing {
		reasons = append(reasons, "job-specific title not found")
	}
	if descriptionMissing {
		reasons = append(reasons, "job-specific description not found")
	}
	if !hasJSONLDJob {
		reasons = append(reasons, "JobPosting JSON-LD data not found")
	}
	if !hasHydrationJob {
		reasons = append(reasons, "job data in hydration state not found")
	}

	activeSignals := emptyContainerCount
	for _, active := range []bool{skeleton, ariaBusy, noscriptRequiresJS} {
		if active {
			activeSignals++
		}
	}
	missingJobData := (titleMissing || descriptionMissing) && !hasJSONLDJob && !hasHydrationJob
	required := missingJobData && (activeSignals >= 2 || (activeSignals >= 1 && bundles))
	if !required {
		return csrAssessment{}
	}

	confidence := "low"
	if activeSignals >= 3 && bundles {
		confidence = "high"
	} else if activeSignals >= 2 || (noscriptRequiresJS && bundles) {
		confidence = "medium"
	}
	return csrAssessment{required: true, confidence: confidence, reasons: reasons}
}

func appContainerIsEmpty(doc *goquery.Document, selector string) bool {
	container := doc.Find(selector).First()
	if container.Length() == 0 {
		return false
	}
	text := strings.Join(strings.Fields(container.Text()), " ")
	if len(text) < 40 {
		return true
	}
	return looksLikeLoadingText(text)
}

func looksLikeLoadingText(value string) bool {
	text := strings.ToLower(strings.Join(strings.Fields(value), " "))
	for _, marker := range []string{"loading...", "loading page", "loading job", "carregando...", "carregando vaga", "please wait"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func hasLoadingSkeleton(doc *goquery.Document) bool {
	found := false
	doc.Find("[class]").Each(func(_ int, element *goquery.Selection) {
		classes, _ := element.Attr("class")
		for _, class := range strings.Fields(strings.ToLower(classes)) {
			if class == "sk" || strings.HasPrefix(class, "sk-") ||
				strings.Contains(class, "skeleton") || strings.Contains(class, "placeholder") ||
				strings.Contains(class, "shimmer") || strings.Contains(class, "loading") {
				found = true
				return
			}
		}
	})
	return found
}

func noscriptRequestsJavaScript(doc *goquery.Document) bool {
	text := strings.ToLower(strings.Join(strings.Fields(doc.Find("noscript").Text()), " "))
	return containsAny(text,
		"javascript", "habilite os scripts", "enable scripts",
		"turn it on", "please turn on", "please enable",
	)
}

func hasExternalJavaScriptBundle(doc *goquery.Document) bool {
	found := false
	doc.Find("script[src]").Each(func(_ int, script *goquery.Selection) {
		src, _ := script.Attr("src")
		if strings.Contains(strings.ToLower(src), ".js") {
			found = true
		}
	})
	return found
}
