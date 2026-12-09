package telnyx

import "testing"

// Carrier records: the status time is Telnyx's own time for the status, and ""
// when the webhook gives none, so the module falls back to the receive time.
func TestStatusTimeCarrierRecord(t *testing.T) {
	m := Message{SentAt: "2026-12-09T15:00:01.000+00:00", CompletedAt: "2026-12-09T15:00:09.000+00:00"}
	if got := StatusTime(EventSent, "2026-12-09T15:00:00Z", m); got != m.SentAt {
		t.Fatalf("message.sent: %q", got)
	}
	if got := StatusTime(EventFinalized, "2026-12-09T15:00:00Z", m); got != m.CompletedAt {
		t.Fatalf("message.finalized: %q", got)
	}
	if got := StatusTime(EventFinalized, "", Message{SentAt: m.SentAt}); got != m.SentAt {
		t.Fatalf("finalized with only sent_at: %q", got)
	}
	if got := StatusTime(EventSent, "2026-12-09T15:00:00Z", Message{}); got != "2026-12-09T15:00:00Z" {
		t.Fatalf("occurred_at: %q", got)
	}
	if got := StatusTime(EventSent, " ", Message{}); got != "" {
		t.Fatalf("no time given: %q", got)
	}
}

// Carrier records: an outbound webhook or send answer that repeats a media url or
// a web address in an error's words can't go out whole.
func TestRepeatsLinksCarrierRecord(t *testing.T) {
	for name, c := range map[string]struct {
		raw  string
		want bool
	}{
		"webhook, no media":       {`{"data":{"id":"ev","payload":{"id":"m","media":[],"errors":[]}}}`, false},
		"webhook, media url":      {`{"data":{"id":"ev","payload":{"id":"m","media":[{"url":"https://firm.example/share/f/abc"}]}}}`, true},
		"webhook, link in error":  {`{"data":{"id":"ev","payload":{"id":"m","errors":[{"code":"1","detail":"can't fetch https://firm.example/share/f/abc"}]}}}`, true},
		"webhook, plain error":    {`{"data":{"id":"ev","payload":{"id":"m","errors":[{"code":"40010","title":"Not 10DLC registered"}]}}}`, false},
		"send answer, no media":   {`{"data":{"id":"m","media":[],"errors":[]}}`, false},
		"send answer, media url":  {`{"data":{"id":"m","media":[{"url":"https://firm.example/share/f/abc"}]}}`, true},
		"empty media url":         {`{"data":{"id":"m","media":[{"url":""}]}}`, false},
		"not JSON is held back":   {`not json`, true},
		"webhook, webhook_url ok": {`{"data":{"id":"ev","payload":{"id":"m","webhook_url":"https://firm.example/hooks/texting-telnyx/telnyx"}}}`, false},
	} {
		if got := RepeatsLinks([]byte(c.raw)); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
