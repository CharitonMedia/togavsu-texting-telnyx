package acceptance

import (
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
