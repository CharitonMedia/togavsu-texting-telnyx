package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/google/uuid"
)

// Carrier records (sms.provider.v1, Patrick's direction of December 9, 2026): every
// text keeps the carrier's own transmission data.

// carrierRecord reads an event's or result's carrier_record. present says the key
// is there; rec is nil when the value is null.
func carrierRecordOf(t *testing.T, m map[string]any) (rec map[string]any, present bool) {
	t.Helper()
	v, present := m["carrier_record"]
	if !present || v == nil {
		return nil, present
	}
	rec, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("carrier_record is not an object: %v", v)
	}
	return rec, true
}

func recordPayload(t *testing.T, rec map[string]any) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(rec["payload_base64"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// recordHeaders checks that a record holds only the allowed headers.
func recordHeaders(t *testing.T, rec map[string]any, allowed ...string) map[string]string {
	t.Helper()
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	raw, _ := rec["headers"].(map[string]any)
	out := map[string]string{}
	for k, v := range raw {
		if !ok[k] {
			t.Fatalf("header %q in the record: %v", k, raw)
		}
		out[k] = v.(string)
	}
	return out
}

// recordHash checks payload_sha256 is the hash of the original bytes and returns
// the record's redacted paths.
func recordHash(t *testing.T, rec map[string]any, original []byte) []string {
	t.Helper()
	sum := sha256.Sum256(original)
	if rec["payload_sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("payload_sha256 %v isn't the hash of the original bytes", rec["payload_sha256"])
	}
	list, ok := rec["redacted"].([]any)
	if !ok {
		t.Fatalf("redacted isn't a list: %v", rec["redacted"])
	}
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.(string))
	}
	return out
}

func rfc3339(t *testing.T, what string, v any) {
	t.Helper()
	s, _ := v.(string)
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		t.Fatalf("%s %q isn't RFC 3339: %v", what, s, err)
	}
}

var webhookHeaders = []string{"telnyx-signature-ed25519", "telnyx-timestamp", "content-type", "date", "x-request-id"}

// MOD-TEL-01 and MOD-TEL-03 with carrier records: a signed picture-only text
// becomes message.received with body "" and its carrier record: the webhook bytes
// with Telnyx's presigned media url replaced by [removed] and every other byte as
// received, redacted naming data.payload.media[0].url, payload_sha256 the hash of
// the original bytes, Telnyx's signing headers only (an Authorization header and a
// cookie the sender added are absent), and signature_verified true. The record
// isn't kept once the event has gone out, and no table holds the media url in a
// record while it waits.
func TestCarrierRecordOnReceivedPictureOnly(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	link := k.fake.AddMedia("image/jpeg", bytes.Repeat([]byte("synthetic jpeg "), 10))
	wh := k.fake.Received(profileID, averyNumber, firmNumber, "", link)
	sig, ts := k.fake.Sign(wh.Body, time.Now())
	bearer, cookie := uuid.NewString(), uuid.NewString()
	k.want(k.NewClient().Raw("POST", "/hooks/texting-telnyx/telnyx", wh.Body,
		"Content-Type", "application/json", "telnyx-signature-ed25519", sig, "telnyx-timestamp", ts,
		"Authorization", "Bearer "+bearer, "Cookie", "session="+cookie), http.StatusOK)
	stored := storedRecordPayloads(t, k)
	if len(stored) != 1 || strings.Contains(stored[0], "media.telnyx.com") || !strings.Contains(stored[0], `"url":"[removed]"`) {
		t.Fatalf("the stored carrier record isn't redacted: %q", stored)
	}
	k.process()
	k.deliverAndWait(1)
	data := k.cons.Events()[0]["data"].(map[string]any)
	body, hasBody := data["body"]
	refs, isList := data["media_refs"].([]any)
	if !hasBody || body != "" || !isList || len(refs) != 1 {
		t.Fatalf("picture-only text: %v", data)
	}
	rec, present := carrierRecordOf(t, data)
	if !present || rec == nil {
		t.Fatalf("no carrier record: %v", data)
	}
	payload := recordPayload(t, rec)
	if strings.Contains(string(payload), "media.telnyx.com") || strings.Contains(string(payload), "X-Amz-Signature") {
		t.Fatalf("the record holds Telnyx's media url: %s", payload)
	}
	if !bytes.Equal(payload, bytes.Replace(wh.Body, []byte(strconv.Quote(link)), []byte(`"[removed]"`), 1)) &&
		!bytes.Equal(payload, bytes.Replace(wh.Body, []byte(jsonString(t, link)), []byte(`"[removed]"`), 1)) {
		t.Fatalf("the record's payload isn't the webhook bytes with only the url removed:\n%s", payload)
	}
	if paths := recordHash(t, rec, wh.Body); len(paths) != 1 || paths[0] != "data.payload.media[0].url" {
		t.Fatalf("redacted: %q", paths)
	}
	h := recordHeaders(t, rec, webhookHeaders...)
	if h["telnyx-signature-ed25519"] != sig || h["telnyx-timestamp"] != ts || !strings.HasPrefix(h["content-type"], "application/json") {
		t.Fatalf("headers: %v", h)
	}
	if rec["source"] != "webhook" || rec["signature_verified"] != true {
		t.Fatalf("record: %v", rec)
	}
	rfc3339(t, "received_at", rec["received_at"])
	for _, secret := range []string{bearer, cookie} {
		if strings.Contains(k.cons.Raw(), secret) || len(k.scan(secret)) != 0 || strings.Contains(k.logs.String(), secret) {
			t.Fatal("a credential the sender added reached the event, a table or the log")
		}
	}
	if n := k.moduleCount(`SELECT count(*) FROM carrier_records`); n != 0 {
		t.Fatalf("%d carrier records kept after the event went out", n)
	}
}

// MOD-TEL-02 with carrier records: send's result carries Telnyx's answer as
// received (api_response, signature_verified false, no headers but content-type,
// date and the request id), a repeat answers the same record, and message.sent
// and message.finalized carry status_at and their webhook's record.
func TestCarrierRecordOnSendAndStatus(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	requestID := uuid.NewString()
	input := map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Your hearing in Testcounty is set. Jordan Testwell"}
	sent, r := k.call("send", requestID, input)
	if !sent.OK {
		t.Fatalf("send: %s", r.Body)
	}
	rec, present := carrierRecordOf(t, sent.Result)
	if !present || rec == nil {
		t.Fatalf("send has no carrier record: %s", r.Body)
	}
	answers := k.fake.SendAnswers()
	if len(answers) != 1 || !bytes.Equal(recordPayload(t, rec), answers[0]) {
		t.Fatal("the send record isn't the fake's answer")
	}
	if paths := recordHash(t, rec, answers[0]); len(paths) != 0 {
		t.Fatalf("a send without media has redacted %q", paths)
	}
	h := recordHeaders(t, rec, "content-type", "date", "x-request-id")
	if h["content-type"] != "application/json" || h["date"] == "" {
		t.Fatalf("send headers: %v", h)
	}
	if rec["source"] != "api_response" || rec["signature_verified"] != false {
		t.Fatalf("send record: %v", rec)
	}
	rfc3339(t, "received_at", rec["received_at"])
	again, _ := k.call("send", requestID, input)
	if ra, _ := carrierRecordOf(t, again.Result); ra == nil || ra["payload_base64"] != rec["payload_base64"] {
		t.Fatalf("a repeat answered another record: %+v", again)
	}

	id := sent.Result["provider_message_id"].(string)
	sentHook, err := k.fake.Status(telnyx.EventSent, id, "sent", "", "")
	if err != nil {
		t.Fatal(err)
	}
	final, err := k.fake.Status(telnyx.EventFinalized, id, "delivered", "0.0040", "USD")
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string][]byte{}
	k.want(k.postSigned(sentHook), http.StatusOK)
	k.want(k.postSigned(final), http.StatusOK)
	k.process()
	k.deliverAndWait(2)
	var finalPayload struct {
		Data struct {
			Payload struct {
				CompletedAt string `json:"completed_at"`
			} `json:"payload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(final.Body, &finalPayload); err != nil {
		t.Fatal(err)
	}
	bodies["sent"], bodies["delivered"] = sentHook.Body, final.Body
	for _, ev := range k.cons.Events() {
		d := ev["data"].(map[string]any)
		status := d["status"].(string)
		if d["status_at"] == nil || d["status_at"] == "" {
			t.Fatalf("%s has no status_at: %v", status, d)
		}
		if status == "delivered" && d["status_at"] != finalPayload.Data.Payload.CompletedAt {
			t.Fatalf("status_at %v, want Telnyx's completed_at %s", d["status_at"], finalPayload.Data.Payload.CompletedAt)
		}
		rec, present := carrierRecordOf(t, d)
		if !present || rec == nil || !bytes.Equal(recordPayload(t, rec), bodies[status]) || rec["signature_verified"] != true || rec["source"] != "webhook" {
			t.Fatalf("%s record: %v", status, d["carrier_record"])
		}
		if paths := recordHash(t, rec, bodies[status]); len(paths) != 0 {
			t.Fatalf("%s: a webhook without media has redacted %q", status, paths)
		}
		recordHeaders(t, rec, webhookHeaders...)
	}
}

// Carrier records and share links: a text with a picture carries the core's share
// link, which Telnyx repeats in its answer and its status webhooks. Under the
// changed contract both get a record with the link replaced by [removed], redacted
// naming its path, payload_sha256 the hash of Telnyx's original bytes and, for the
// signed webhook, signature_verified true. The link is in no event, response,
// table or log. (This replaces TestCarrierRecordNullWhenShareLinkRepeated, which
// expected null records here under the earlier contract.)
func TestCarrierRecordRedactsShareLink(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	share := testShareLink()
	sent, r := k.call("send", "", map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "The notice", "media": []string{share}})
	if !sent.OK {
		t.Fatalf("send: %s", r.Body)
	}
	rec, present := carrierRecordOf(t, sent.Result)
	if !present || rec == nil {
		t.Fatalf("send carrier_record: %v", sent.Result)
	}
	answers := k.fake.SendAnswers()
	if len(answers) != 1 || !bytes.Contains(answers[0], []byte("/share/f/")) {
		t.Fatal("the fake's answer doesn't repeat the share link")
	}
	if paths := recordHash(t, rec, answers[0]); len(paths) != 1 || paths[0] != "data.media[0].url" {
		t.Fatalf("send redacted: %q", paths)
	}
	if strings.Contains(string(recordPayload(t, rec)), "/share/f/") || rec["signature_verified"] != false {
		t.Fatalf("send record: %s", recordPayload(t, rec))
	}
	final, err := k.fake.Status(telnyx.EventFinalized, sent.Result["provider_message_id"].(string), "delivered", "0.0100", "USD")
	if err != nil {
		t.Fatal(err)
	}
	k.want(k.postSigned(final), http.StatusOK)
	stored := storedRecordPayloads(t, k)
	if len(stored) != 1 || strings.Contains(stored[0], "/share/f/") || !strings.Contains(stored[0], `"url":"[removed]"`) {
		t.Fatalf("the stored carrier record isn't redacted: %q", stored)
	}
	k.process()
	k.deliverAndWait(1)
	d := k.cons.Events()[0]["data"].(map[string]any)
	srec, present := carrierRecordOf(t, d)
	if !present || srec == nil || d["status_at"] == "" {
		t.Fatalf("status: %v", d)
	}
	if paths := recordHash(t, srec, final.Body); len(paths) != 1 || paths[0] != "data.payload.media[0].url" {
		t.Fatalf("status redacted: %q", paths)
	}
	if strings.Contains(string(recordPayload(t, srec)), "/share/f/") || srec["signature_verified"] != true || srec["source"] != "webhook" {
		t.Fatalf("status record: %v", srec)
	}
	if strings.Contains(r.Body, share) || strings.Contains(k.cons.Raw(), share) || strings.Contains(k.logs.String(), share) || len(k.scan(share)) != 0 {
		t.Fatal("the share link got out")
	}
}

// testShareLink is a CORE-44 file share link in its real shape: the firm's host,
// /share/f/ and a base64url token of 32 bytes in the path, with no query string
// (core internal/core/file_share.go).
func testShareLink() string {
	token := sha256.Sum256([]byte(uuid.NewString()))
	return "https://firm.example/share/f/" + base64.RawURLEncoding.EncodeToString(token[:])
}

// storedRecordPayloads decodes the payload of every record waiting in
// carrier_records, so a check sees the bytes and not their base64.
func storedRecordPayloads(t *testing.T, k *kit) []string {
	t.Helper()
	rows, err := k.ModuleDB(textingtelnyx.ID).Query(`SELECT record->>'payload_base64' FROM carrier_records`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b64 string
		if err := rows.Scan(&b64); err != nil {
			t.Fatal(err)
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// jsonString is s as encoding/json writes it, which escapes & as \u0026.
func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Carrier records: a webhook body over 256 KiB goes out with carrier_record null,
// and the log says so without the body.
func TestCarrierRecordNullOverLimit(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	marker := "Avery Sample " + uuid.NewString()
	wh := k.fake.Received(profileID, averyNumber, firmNumber, marker+" "+strings.Repeat("long letter ", 300*1024/12))
	if len(wh.Body) <= 256*1024 {
		t.Fatalf("the webhook is only %d bytes", len(wh.Body))
	}
	k.want(k.postSigned(wh), http.StatusOK)
	k.process()
	k.deliverAndWait(1)
	d := k.cons.Events()[0]["data"].(map[string]any)
	if rec, present := carrierRecordOf(t, d); !present || rec != nil {
		t.Fatalf("carrier_record over the limit: present %v", present)
	}
	if !strings.HasPrefix(d["body"].(string), marker) {
		t.Fatal("the text itself didn't come through")
	}
	if !strings.Contains(k.logs.String(), "carrier record left out") || strings.Contains(k.logs.String(), marker) {
		t.Fatalf("log: %s", k.logs.String())
	}
}
