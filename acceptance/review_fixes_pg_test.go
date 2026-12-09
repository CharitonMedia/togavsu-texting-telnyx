package acceptance

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/google/uuid"
)

// postsToMessages counts POST /v2/messages the Telnyx fake received.
func (k *kit) postsToMessages() int {
	n := 0
	for _, r := range k.fake.Requests() {
		if r.Method == http.MethodPost && r.Path == "/v2/messages" {
			n++
		}
	}
	return n
}

func refusal429() faketelnyx.Refusal {
	return faketelnyx.Refusal{HTTPStatus: http.StatusTooManyRequests, Code: "10011", Title: "Too many requests", Detail: "Slow down."}
}

// MOD-TEL-02 (review P2, send idempotency): when Telnyx takes a text but its answer
// is lost, the send keeps an unknown-outcome receipt, and a repeat of the same
// request_id answers from it without posting the text again.
func TestMODTEL02LostAnswerNeverSendsTwice(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	input := map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Your hearing in Testcounty is set. Jordan Testwell"}
	requestID := uuid.NewString()
	k.fake.DropNextAnswer()
	first, r := k.call("send", requestID, input)
	if first.OK || first.Error.Code != "unavailable" || !strings.Contains(first.Error.Message, "may have taken this text") {
		t.Fatalf("lost answer: %s", r.Body)
	}
	if len(k.fake.Sent()) != 1 || k.postsToMessages() != 1 {
		t.Fatalf("Telnyx got %d texts, %d posts", len(k.fake.Sent()), k.postsToMessages())
	}
	again, _ := k.call("send", requestID, input)
	if again.OK || again.Error.Code != first.Error.Code || again.Error.Message != first.Error.Message {
		t.Fatalf("repeat answered differently: %+v", again)
	}
	if len(k.fake.Sent()) != 1 || k.postsToMessages() != 1 {
		t.Fatalf("a repeat sent the text again: %d texts, %d posts", len(k.fake.Sent()), k.postsToMessages())
	}
	if k.moduleCount(`SELECT count(*) FROM contract_request_ids WHERE request_id=$1 AND result IS NOT NULL`, requestID) != 1 {
		t.Fatal("no unknown-outcome receipt was kept")
	}

	// A claim whose answer was never saved (the receipt write failed after the send)
	// answers the unknown outcome and never posts.
	orphan := uuid.NewString()
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`INSERT INTO contract_request_ids(sender,request_id,operation,result,created_at) VALUES($1,$2,'sms/send',NULL,$3)`,
		fixtureID, orphan, time.Now()); err != nil {
		t.Fatal(err)
	}
	stuck, _ := k.call("send", orphan, input)
	if stuck.OK || !strings.Contains(stuck.Error.Message, "may have taken this text") || k.postsToMessages() != 1 {
		t.Fatalf("a claim with no saved answer: %+v, %d posts", stuck, k.postsToMessages())
	}

	// A refusal keeps no receipt, so the consumer may try the same request_id again.
	k.fake.RefuseNext(refusal429())
	retry := uuid.NewString()
	if busy, _ := k.call("send", retry, input); busy.OK || busy.Error.Code != "unavailable" {
		t.Fatalf("rate limited: %+v", busy)
	}
	if ok, _ := k.call("send", retry, input); !ok.OK {
		t.Fatalf("retry after a refusal: %+v", ok)
	}
	if len(k.fake.Sent()) != 2 {
		t.Fatalf("%d texts accepted, want 2", len(k.fake.Sent()))
	}
}

// MOD-TEL-01 (review P2, inbox ceiling): an inbox row that keeps failing is retried
// until the ceiling, then marked failed with a logged reason that holds no key, and
// deleted once it is older than retention_days.
func TestMODTEL01InboxRowStopsAndIsCleanedUp(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	// A key Telnyx refuses: the inbound text can't learn its number id, so it fails.
	badKey := "KEYREFUSED" + strings.ReplaceAll(uuid.NewString(), "-", "")
	k.Admin.Must(http.StatusOK, "PUT", "/api/v1/modules/"+textingtelnyx.ID+"/settings", map[string]string{"telnyx_api_key": badKey})
	wh := k.fake.Received(profileID, averyNumber, firmNumber, "Hello from Avery Sample")
	k.want(k.postSigned(wh), http.StatusOK)
	k.process()
	if k.moduleCount(`SELECT count(*) FROM webhook_inbox WHERE telnyx_event_id=$1 AND status='retrying' AND retry_count=1`, wh.EventID) != 1 {
		t.Fatal("a failed row wasn't left to retry")
	}
	// Jump to the last try.
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE webhook_inbox SET retry_count=1000000, next_attempt_at=now() - interval '1 minute' WHERE telnyx_event_id=$1`, wh.EventID); err != nil {
		t.Fatal(err)
	}
	k.process()
	if k.moduleCount(`SELECT count(*) FROM webhook_inbox WHERE telnyx_event_id=$1 AND status='failed' AND status_detail LIKE 'Stopped after %'`, wh.EventID) != 1 {
		t.Fatal("the row wasn't marked failed at the ceiling")
	}
	logs := k.logs.String()
	if !strings.Contains(logs, "stopped after 1000001 tries") || strings.Contains(logs, badKey) {
		t.Fatalf("the stop wasn't logged, or the log holds the key:\n%s", logs)
	}
	// A failed row isn't tried again.
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE webhook_inbox SET next_attempt_at=now() - interval '1 minute' WHERE telnyx_event_id=$1`, wh.EventID); err != nil {
		t.Fatal(err)
	}
	k.process()
	if k.moduleCount(`SELECT retry_count FROM webhook_inbox WHERE telnyx_event_id=$1`, wh.EventID) != 1000001 {
		t.Fatal("a failed row was tried again")
	}
	// After retention_days (30) the failed row is deleted.
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE webhook_inbox SET received_at = now() - interval '31 days' WHERE telnyx_event_id=$1`, wh.EventID); err != nil {
		t.Fatal(err)
	}
	if err := k.server.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if k.moduleCount(`SELECT count(*) FROM webhook_inbox WHERE telnyx_event_id=$1`, wh.EventID) != 0 {
		t.Fatal("a failed row outlived retention_days")
	}
}

// numberListings counts the fake's GET of the messaging profile's phone numbers.
func (k *kit) numberListings() int {
	n := 0
	for _, r := range k.fake.Requests() {
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/phone_numbers") {
			n++
		}
	}
	return n
}

// MOD-TEL-02 (review P2, number lookups): send finds the from number in the
// profile_numbers cache and lists the profile's numbers only when the cache misses.
func TestMODTEL02SendUsesNumberCache(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	input := map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Your hearing in Testcounty is set. Jordan Testwell"}
	if first, _ := k.call("send", "", input); !first.OK || k.numberListings() != 1 {
		t.Fatalf("a cold cache: %+v, %d listings", first, k.numberListings())
	}
	for i := 0; i < 3; i++ {
		if again, _ := k.call("send", "", input); !again.OK {
			t.Fatalf("send %d: %+v", i, again)
		}
	}
	if k.numberListings() != 1 || len(k.fake.Sent()) != 4 {
		t.Fatalf("%d listings for 4 sends, %d texts", k.numberListings(), len(k.fake.Sent()))
	}
	for _, m := range k.fake.Sent() {
		if m.From != firmNumber {
			t.Fatalf("sent from %s", m.From)
		}
	}
	// A number the cache doesn't have is looked up, and still refused when it isn't on the profile.
	if off, _ := k.call("send", "", map[string]any{"provider_number_id": "num-not-ours", "to_e164": averyNumber, "body": "x"}); off.OK || off.Error.Code != "invalid_input" || k.numberListings() != 2 {
		t.Fatalf("a number off the profile: %+v, %d listings", off, k.numberListings())
	}
}
