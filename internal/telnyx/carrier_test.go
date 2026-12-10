package telnyx

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// shareLink is a CORE-44 file share link in its real shape: the firm's host,
// /share/f/ and a base64url token of 32 bytes in the path, with no query string
// (core internal/core/file_share.go).
func shareLink(seed string) string {
	token := sha256.Sum256([]byte(seed))
	return "https://firm.example/share/f/" + base64.RawURLEncoding.EncodeToString(token[:])
}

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
	share := shareLink("first")
	other := shareLink("second")
	escaped := strings.ReplaceAll(shareLink("third"), "/", `\/`)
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
			`{"data":{"id":"m","media":[{"url":"` + share + `","content_type":null},{"url":"` + other + `"}],"errors":[{"code":"40300","detail":"Couldn't fetch ` + share + `"}],"text":"See the file"}}`,
			[]string{share, other},
			`{"data":{"id":"m","media":[{"url":"[removed]","content_type":null},{"url":"[removed]"}],"errors":[{"code":"40300","detail":"[removed]"}],"text":"See the file"}}`,
			[]string{"data.media[0].url", "data.media[1].url", "data.errors[0].detail"},
		},
		"status webhook, link in an error without the send's links": {
			`{"data":{"payload":{"media":[],"errors":[{"title":"Media fetch failed","detail":"can't fetch ` + share + `"}]}}}`,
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
		"share link in the message text, no links given": {
			`{"data":{"event_type":"message.finalized","payload":{"id":"m","text":"Here is your notice: ` + share + ` thanks","media":[],"errors":[]}}}`,
			nil,
			`{"data":{"event_type":"message.finalized","payload":{"id":"m","text":"[removed]","media":[],"errors":[]}}}`,
			[]string{"data.payload.text"},
		},
		"share link in an unrelated field, escaped, no links given": {
			`{"data":{"payload":{"id":"m","tags":["` + escaped + `"],"subject":"Copy of ` + other + `"}}}`,
			nil,
			`{"data":{"payload":{"id":"m","tags":["[removed]"],"subject":"[removed]"}}}`,
			[]string{"data.payload.tags[0]", "data.payload.subject"},
		},
		"share link passed on inside another address": {
			`{"data":{"payload":{"note":"https://carrier.example/fetch/https%3A%2F%2Ffirm.example%2Fshare%2Ff%2Fabc"}}}`,
			nil,
			`{"data":{"payload":{"note":"[removed]"}}}`,
			[]string{"data.payload.note"},
		},
		"client's maps link in the message text stays": {
			`{"data":{"event_type":"message.received","payload":{"id":"m","text":"Meet me here https://maps.example/?q=Kirksville+MO&z=12","media":[],"errors":[]}}}`,
			nil,
			`{"data":{"event_type":"message.received","payload":{"id":"m","text":"Meet me here https://maps.example/?q=Kirksville+MO&z=12","media":[],"errors":[]}}}`,
			[]string{},
		},
		"firm's link with a query in a send answer's text stays": {
			`{"data":{"id":"m","text":"Pay here https://pay.example/invoice?id=7","media":[]}}`,
			nil,
			`{"data":{"id":"m","text":"Pay here https://pay.example/invoice?id=7","media":[]}}`,
			[]string{},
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
