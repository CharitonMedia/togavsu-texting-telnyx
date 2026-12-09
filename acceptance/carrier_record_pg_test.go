package acceptance

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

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

func rfc3339(t *testing.T, what string, v any) {
	t.Helper()
	s, _ := v.(string)
	if _, err := time.Parse(time.RFC3339Nano, s); err != nil {
		t.Fatalf("%s %q isn't RFC 3339: %v", what, s, err)
	}
}

var webhookHeaders = []string{"telnyx-signature-ed25519", "telnyx-timestamp", "content-type", "date", "x-request-id"}

// MOD-TEL-01 and MOD-TEL-03 with carrier records: a signed picture-only text
// becomes message.received with body "" and its carrier record: the exact webhook
// bytes, Telnyx's signing headers only (an Authorization header and a cookie the
// sender added are absent), and signature_verified true. The record isn't kept
// once the event has gone out.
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
	if !bytes.Equal(recordPayload(t, rec), wh.Body) {
		t.Fatal("the record's payload isn't the exact webhook bytes")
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
		recordHeaders(t, rec, webhookHeaders...)
	}
}

// Carrier records and share links: a text with a picture carries the core's share
// link, which Telnyx repeats in its answer and its status webhooks. Those bytes
// can't go out whole, so the records are null, the log says so, and the link is in
// no event, response, table or log.
func TestCarrierRecordNullWhenShareLinkRepeated(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	share := "https://firm.example/files/share/" + uuid.NewString() + "?token=" + uuid.NewString()
	sent, r := k.call("send", "", map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "The notice", "media": []string{share}})
	if !sent.OK {
		t.Fatalf("send: %s", r.Body)
	}
	if rec, present := carrierRecordOf(t, sent.Result); !present || rec != nil {
		t.Fatalf("send carrier_record: %v", sent.Result)
	}
	final, err := k.fake.Status(telnyx.EventFinalized, sent.Result["provider_message_id"].(string), "delivered", "0.0100", "USD")
	if err != nil {
		t.Fatal(err)
	}
	k.want(k.postSigned(final), http.StatusOK)
	k.process()
	k.deliverAndWait(1)
	d := k.cons.Events()[0]["data"].(map[string]any)
	if rec, present := carrierRecordOf(t, d); !present || rec != nil || d["status_at"] == "" {
		t.Fatalf("status: %v", d)
	}
	if !strings.Contains(k.logs.String(), "carrier record left out") {
		t.Fatal("the log doesn't say the record was left out")
	}
	if strings.Contains(r.Body, share) || strings.Contains(k.cons.Raw(), share) || strings.Contains(k.logs.String(), share) || len(k.scan(share)) != 0 {
		t.Fatal("the share link got out")
	}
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
