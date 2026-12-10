package telnyx

import (
	"encoding/json"
	"strings"
	"testing"
)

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

// Carrier records: RedactMedia replaces the characters of every media address,
// share link and signed URL with [removed] in place, leaves every other byte as
// received, and lists each path it replaced. It replaces the earlier
// RepeatsLinks test: under the changed contract such bodies get a redacted
// record instead of none.
func TestRedactMediaCarrierRecord(t *testing.T) {
	share := "https://firm.example/files/share/abc?token=t1"
	for name, c := range map[string]struct {
		raw   string
		links []string
		want  string
		paths []string
	}{
		"received, Telnyx media url": {
			`{"data":{"event_type":"message.received","payload":{"id":"m","media":[{"url":"https://media.telnyx.com/a/image?X-Amz-Signature=s","content_type":"image/jpeg","size":1}],"errors":[]}},"meta":{"delivered_to":"https://firm.example/hooks/texting-telnyx/telnyx"}}`,
			nil,
			`{"data":{"event_type":"message.received","payload":{"id":"m","media":[{"url":"[removed]","content_type":"image/jpeg","size":1}],"errors":[]}},"meta":{"delivered_to":"https://firm.example/hooks/texting-telnyx/telnyx"}}`,
			[]string{"data.payload.media[0].url"},
		},
		"send answer, share links in media and an error": {
			`{"data":{"id":"m","media":[{"url":"` + share + `","content_type":null},{"url":"https://firm.example/files/share/def"}],"errors":[{"code":"40300","detail":"Couldn't fetch ` + share + `"}],"text":"See the file"}}`,
			[]string{share, "https://firm.example/files/share/def"},
			`{"data":{"id":"m","media":[{"url":"[removed]","content_type":null},{"url":"[removed]"}],"errors":[{"code":"40300","detail":"[removed]"}],"text":"See the file"}}`,
			[]string{"data.media[0].url", "data.media[1].url", "data.errors[0].detail"},
		},
		"status webhook, link in an error without the send's links": {
			`{"data":{"payload":{"media":[],"errors":[{"title":"Media fetch failed","detail":"can't fetch https://firm.example/files/share/abc"}]}}}`,
			nil,
			`{"data":{"payload":{"media":[],"errors":[{"title":"Media fetch failed","detail":"[removed]"}]}}}`,
			[]string{"data.payload.errors[0].detail"},
		},
		"escaped address, pretty printed": {
			"{\n  \"data\" : {\"media\": [ {\"url\" : \"https:\\/\\/media.telnyx.com\\/a?x=1\\u0026y=2\"} ] }\n}\n",
			nil,
			"{\n  \"data\" : {\"media\": [ {\"url\" : \"[removed]\"} ] }\n}\n",
			[]string{"data.media[0].url"},
		},
		"signed URL anywhere": {
			`{"data":{"payload":{"note":"https://bucket.example/x?X-Amz-Signature=s","webhook_url":"https://firm.example/hooks/texting-telnyx/telnyx"}}}`,
			nil,
			`{"data":{"payload":{"note":"[removed]","webhook_url":"https://firm.example/hooks/texting-telnyx/telnyx"}}}`,
			[]string{"data.payload.note"},
		},
		"no media": {
			`{"data":{"payload":{"id":"m","text":"Hello from Avery Sample","media":[],"errors":[{"code":"40010","title":"Not 10DLC registered"}],"cost":{"amount":"0.0040"}}}}`,
			nil,
			`{"data":{"payload":{"id":"m","text":"Hello from Avery Sample","media":[],"errors":[{"code":"40010","title":"Not 10DLC registered"}],"cost":{"amount":"0.0040"}}}}`,
			[]string{},
		},
	} {
		got, paths, err := RedactMedia([]byte(c.raw), c.links)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if string(got) != c.want {
			t.Errorf("%s:\n got  %s\n want %s", name, got, c.want)
		}
		if paths == nil || strings.Join(paths, "|") != strings.Join(c.paths, "|") {
			t.Errorf("%s: paths %q, want %q", name, paths, c.paths)
		}
		if !json.Valid(got) {
			t.Errorf("%s: the result isn't JSON", name)
		}
	}
	for _, bad := range []string{`not json`, `{"data":`, ``} {
		if _, _, err := RedactMedia([]byte(bad), nil); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}
