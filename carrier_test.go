package textingtelnyx

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/google/uuid"
)

// Carrier records: a webhook's record keeps the exact bytes and only Telnyx's
// signing and timing headers, content-type, date and the request id. An
// authorization header, a cookie and every other header are left out.
func TestWebhookRecordKeepsOnlyCarrierHeaders(t *testing.T) {
	var logs bytes.Buffer
	at := time.Date(2026, 12, 9, 15, 4, 5, 0, time.FixedZone("CST", -6*3600))
	srv := New(Config{Log: log.New(&logs, "", 0), Now: func() time.Time { return at }})
	fake := faketelnyx.Start(t)
	wh := fake.Received("profile-sample", "+15555550199", "+15555550100", "Hello from Avery Sample")
	sig, ts := fake.Sign(wh.Body, at)
	bearer, cookie, apiKey := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h := http.Header{}
	h.Set("Telnyx-Signature-Ed25519", sig)
	h.Set("Telnyx-Timestamp", ts)
	h.Set("Content-Type", "application/json")
	h.Set("Date", at.UTC().Format(http.TimeFormat))
	h.Set("X-Request-Id", "req-synthetic-1")
	h.Set("Authorization", "Bearer "+bearer)
	h.Set("Cookie", "session="+cookie)
	h.Set("X-Api-Key", apiKey)
	h.Set("User-Agent", "telnyx-webhooks")
	h.Set("X-Togavsu-Inbound-Hook", "telnyx")

	rec := srv.webhookRecord(telnyx.EventReceived, at, h, wh.Body)
	if rec == nil {
		t.Fatal("no record")
	}
	got, err := base64.StdEncoding.DecodeString(rec.PayloadBase64)
	if err != nil || !bytes.Equal(got, wh.Body) {
		t.Fatalf("payload isn't the exact webhook bytes: %v", err)
	}
	want := map[string]string{
		"telnyx-signature-ed25519": sig,
		"telnyx-timestamp":         ts,
		"content-type":             "application/json",
		"date":                     at.UTC().Format(http.TimeFormat),
		"x-request-id":             "req-synthetic-1",
	}
	if len(rec.Headers) != len(want) {
		t.Fatalf("headers: %v", rec.Headers)
	}
	for k, v := range want {
		if rec.Headers[k] != v {
			t.Fatalf("header %s = %q, want %q", k, rec.Headers[k], v)
		}
	}
	raw, _ := carrierRecordJSON(rec)
	for _, secret := range []string{bearer, cookie, apiKey, "authorization", "cookie", "user-agent"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(secret)) {
			t.Fatalf("the record holds %q", secret)
		}
	}
	if rec.Source != "webhook" || !rec.SignatureVerified || rec.ReceivedAt != "2026-12-09T21:04:05Z" {
		t.Fatalf("record: %+v", rec)
	}
	// A body with no media is kept byte for byte: redacted is [] and the hash is
	// the original's.
	if rec.Redacted == nil || len(rec.Redacted) != 0 || !strings.Contains(string(raw), `"redacted":[]`) || rec.PayloadSHA256 != sha256Hex(wh.Body) {
		t.Fatalf("record: %+v", rec)
	}
	// A webhook type that becomes no contract event gets no record.
	if srv.webhookRecord("message.unknown", at, h, wh.Body) != nil {
		t.Fatal("a record for a webhook that becomes no event")
	}
}

// Carrier records: a body over 256 KiB gets no record and a log line that says so
// without the body. A body at the limit is kept.
func TestCarrierRecordSizeLimit(t *testing.T) {
	var logs bytes.Buffer
	srv := New(Config{Log: log.New(&logs, "", 0)})
	marker := "Avery Sample " + uuid.NewString()
	over := []byte(marker + strings.Repeat("x", 256*1024))
	if rec := srv.newCarrierRecord(sourceWebhook, "message.received webhook", time.Now(), http.Header{}, webhookRecordHeaders, over, true, nil); rec != nil {
		t.Fatal("a record over the limit")
	}
	if !strings.Contains(logs.String(), "carrier record left out") || strings.Contains(logs.String(), marker) {
		t.Fatalf("log: %s", logs.String())
	}
	at := []byte(`{"text":"` + strings.Repeat("x", 256*1024-len(`{"text":""}`)) + `"}`)
	if rec := srv.newCarrierRecord(sourceWebhook, "message.received webhook", time.Now(), http.Header{}, webhookRecordHeaders, at, true, nil); rec == nil {
		t.Fatal("a body at the limit lost its record")
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// testShareLink is a CORE-44 file share link in its real shape: the firm's host,
// /share/f/ and a base64url token of 32 bytes in the path, with no query string
// (core internal/core/file_share.go).
func testShareLink() string {
	token := sha256.Sum256([]byte(uuid.NewString()))
	return "https://firm.example/share/f/" + base64.RawURLEncoding.EncodeToString(token[:])
}

// recordBody decodes a record's payload and checks it is JSON.
func recordBody(t *testing.T, rec *carrierRecord) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(rec.PayloadBase64)
	if err != nil || !json.Valid(b) {
		t.Fatalf("payload: %v", err)
	}
	return b
}

// Carrier records: an inbound webhook and a status webhook with Telnyx media urls,
// and a send answer that repeats the send's share links, all get a record. The
// record holds no address from the input: each is replaced with [removed], listed
// in redacted, and payload_sha256 is the hash of the original bytes. The log names
// no link. (This replaces TestCarrierRecordHoldsNoShareLink, which expected no
// record for these bodies under the earlier contract.)
func TestCarrierRecordRemovesMediaAddresses(t *testing.T) {
	var logs bytes.Buffer
	srv := New(Config{Log: log.New(&logs, "", 0)})
	fake := faketelnyx.Start(t)
	inboundLink := fake.AddMedia("image/jpeg", []byte("synthetic jpeg"))
	share := testShareLink()
	echoed := testShareLink()
	h := http.Header{"Content-Type": {"application/json"}}

	inbound := fake.Received("profile-sample", "+15555550199", "+15555550100", "A picture from Avery Sample", inboundLink)
	// A share link echoed in the message text, with no query string, in a webhook
	// the module redacts with no share-link list.
	echoText := "Is this the file? " + echoed
	echo := fake.Received("profile-sample", "+15555550199", "+15555550100", echoText)
	status := []byte(`{"data":{"event_type":"message.finalized","id":"ev-1","payload":{"id":"m-1","media":[{"url":"` + share + `","content_type":null}],` +
		`"errors":[{"code":"40300","title":"Media fetch failed","detail":"Couldn't fetch ` + share + `"}]}},"meta":{"attempt":1}}`)
	answer := telnyxAnswer{Header: http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req-3"}},
		Raw: []byte(`{"data":{"id":"m-1","text":"The notice","media":[{"url":"` + share + `","content_type":null,"size":null}],"errors":[]}}`), At: time.Now()}

	for _, c := range []struct {
		name     string
		rec      *carrierRecord
		raw      []byte
		paths    []string
		links    []string
		verified bool
		values   []string // the original value of each [removed], when it isn't the link alone
	}{
		{"message.received", srv.webhookRecord(telnyx.EventReceived, time.Now(), h, inbound.Body), inbound.Body, []string{"data.payload.media[0].url"}, []string{inboundLink}, true, nil},
		{"message.received, share link in the text", srv.webhookRecord(telnyx.EventReceived, time.Now(), h, echo.Body), echo.Body, []string{"data.payload.text"}, []string{echoed}, true, []string{echoText}},
		{"message.finalized", srv.webhookRecord(telnyx.EventFinalized, time.Now(), h, status), status, []string{"data.payload.media[0].url", "data.payload.errors[0].detail"}, []string{share}, true, []string{share, "Couldn't fetch " + share}},
		{"send answer", srv.sendRecord(answer, []string{share}), answer.Raw, []string{"data.media[0].url"}, []string{share}, false, nil},
	} {
		if c.rec == nil {
			t.Fatalf("%s: no record", c.name)
		}
		body := recordBody(t, c.rec)
		for _, link := range c.links {
			if strings.Contains(string(body), link) {
				t.Fatalf("%s: the record holds %s", c.name, link)
			}
		}
		if strings.Contains(string(body), "X-Amz-Signature") || strings.Contains(string(body), "token=") {
			t.Fatalf("%s: a signed URL is in the record: %s", c.name, body)
		}
		if strings.Join(c.rec.Redacted, "|") != strings.Join(c.paths, "|") {
			t.Fatalf("%s: redacted %q, want %q", c.name, c.rec.Redacted, c.paths)
		}
		if c.rec.PayloadSHA256 != sha256Hex(c.raw) || c.rec.SignatureVerified != c.verified {
			t.Fatalf("%s: record %+v", c.name, c.rec)
		}
		// Every other byte is as received: putting the addresses back gives the original.
		restored := string(body)
		values := c.values
		if values == nil {
			values = c.links
		}
		for _, v := range values {
			restored = strings.Replace(restored, `"[removed]"`, strconv.Quote(v), 1)
		}
		if restored != strings.ReplaceAll(string(c.raw), `\u0026`, "&") && restored != string(c.raw) {
			t.Fatalf("%s: other bytes changed:\n%s\n%s", c.name, restored, c.raw)
		}
	}
	if strings.Contains(logs.String(), share) || strings.Contains(logs.String(), echoed) || strings.Contains(logs.String(), inboundLink) {
		t.Fatalf("log: %s", logs.String())
	}

	// A send answer without media is kept byte for byte, with redacted [].
	plain := telnyxAnswer{Header: http.Header{"Content-Type": {"application/json"}, "Content-Length": {"30"}, "X-Request-Id": {"req-2"}}, Raw: []byte(`{"data":{"id":"m-2","media":[]}}`), At: time.Now()}
	rec := srv.sendRecord(plain, nil)
	if rec == nil || rec.Source != "api_response" || rec.SignatureVerified || len(rec.Headers) != 2 || rec.Headers["x-request-id"] != "req-2" {
		t.Fatalf("send record: %+v", rec)
	}
	if !bytes.Equal(recordBody(t, rec), plain.Raw) || rec.Redacted == nil || len(rec.Redacted) != 0 || rec.PayloadSHA256 != sha256Hex(plain.Raw) {
		t.Fatalf("send record: %+v", rec)
	}
}

// Carrier records: a body that isn't JSON gets no record, since its media
// addresses can't be found, and the log says so without the body.
func TestCarrierRecordNullWhenNotJSON(t *testing.T) {
	var logs bytes.Buffer
	srv := New(Config{Log: log.New(&logs, "", 0)})
	marker := "Avery Sample " + uuid.NewString()
	raw := []byte(`<html>` + marker + ` https://media.telnyx.com/a?X-Amz-Signature=s</html>`)
	if rec := srv.webhookRecord(telnyx.EventReceived, time.Now(), http.Header{}, raw); rec != nil {
		t.Fatalf("a record for a body that isn't JSON: %+v", rec)
	}
	if rec := srv.sendRecord(telnyxAnswer{Header: http.Header{}, Raw: raw, At: time.Now()}, nil); rec != nil {
		t.Fatalf("a send record for a body that isn't JSON: %+v", rec)
	}
	if !strings.Contains(logs.String(), "carrier record left out") || strings.Contains(logs.String(), marker) || strings.Contains(logs.String(), "X-Amz") {
		t.Fatalf("log: %s", logs.String())
	}
}
