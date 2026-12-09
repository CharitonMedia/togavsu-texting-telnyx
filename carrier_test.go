package textingtelnyx

import (
	"bytes"
	"encoding/base64"
	"log"
	"net/http"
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
	if rec := srv.newCarrierRecord(sourceWebhook, "message.received webhook", time.Now(), http.Header{}, webhookRecordHeaders, over, true); rec != nil {
		t.Fatal("a record over the limit")
	}
	if !strings.Contains(logs.String(), "carrier record left out") || strings.Contains(logs.String(), marker) {
		t.Fatalf("log: %s", logs.String())
	}
	at := bytes.Repeat([]byte("x"), 256*1024)
	if rec := srv.newCarrierRecord(sourceWebhook, "message.received webhook", time.Now(), http.Header{}, webhookRecordHeaders, at, true); rec == nil {
		t.Fatal("a body at the limit lost its record")
	}
}

// Carrier records: an outbound webhook or send answer that repeats a share link the
// module sent gets no record, and the log names no link.
func TestCarrierRecordHoldsNoShareLink(t *testing.T) {
	var logs bytes.Buffer
	srv := New(Config{Log: log.New(&logs, "", 0)})
	share := "https://firm.example/share/f/" + uuid.NewString()
	hook := []byte(`{"data":{"event_type":"message.finalized","id":"ev-1","payload":{"id":"m-1","media":[{"url":"` + share + `"}]}}}`)
	if srv.webhookRecord(telnyx.EventFinalized, time.Now(), http.Header{}, hook) != nil {
		t.Fatal("a status webhook record repeats the share link")
	}
	answer := telnyxAnswer{Header: http.Header{"Content-Type": {"application/json"}}, Raw: []byte(`{"data":{"id":"m-1","media":[{"url":"` + share + `"}]}}`), At: time.Now()}
	if srv.sendRecord(answer, true) != nil {
		t.Fatal("a send record repeats the share link")
	}
	if strings.Contains(logs.String(), share) || !strings.Contains(logs.String(), "repeats a file share link") {
		t.Fatalf("log: %s", logs.String())
	}
	plain := telnyxAnswer{Header: http.Header{"Content-Type": {"application/json"}, "Content-Length": {"30"}, "X-Request-Id": {"req-2"}}, Raw: []byte(`{"data":{"id":"m-2","media":[]}}`), At: time.Now()}
	rec := srv.sendRecord(plain, false)
	if rec == nil || rec.Source != "api_response" || rec.SignatureVerified || len(rec.Headers) != 2 || rec.Headers["x-request-id"] != "req-2" {
		t.Fatalf("send record: %+v", rec)
	}
}
