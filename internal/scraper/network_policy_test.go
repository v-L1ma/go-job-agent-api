package scraper

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPublicAddressRejectsSpecialAndMappedRanges(t *testing.T) {
	for _, raw := range []string{"100.64.0.1", "192.0.2.1", "198.18.0.1", "::ffff:127.0.0.1", "2001:db8::1", "fe80::1", "fc00::1", "169.254.169.254"} {
		if isPublicAddress(net.ParseIP(raw)) {
			t.Errorf("expected rejection: %s", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if !isPublicAddress(net.ParseIP(raw)) {
			t.Errorf("expected acceptance: %s", raw)
		}
	}
}

func TestSameOriginPolicyStopsBeforeRedirectOrFallback(t *testing.T) {
	var calls atomic.Int32
	unapproved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer unapproved.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, unapproved.URL, http.StatusFound)
	}))
	defer origin.Close()
	engine := NewWithJina(FetchConfig{AllowPrivateAddresses: true, SameOriginRedirects: true}, JinaConfig{BaseURL: unapproved.URL, AllowPrivateTargets: true})
	result := engine.ScrapeContext(t.Context(), origin.URL+"/jobs/42")
	if result.Status != "fetch_failed" || result.FallbackUsed || calls.Load() != 0 {
		t.Fatalf("unexpected result: status=%s fallback=%v calls=%d", result.Status, result.FallbackUsed, calls.Load())
	}
}
