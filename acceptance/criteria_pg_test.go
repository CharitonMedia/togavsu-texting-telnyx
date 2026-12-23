package acceptance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/google/uuid"
)

// MOD-TEL-01: a correctly signed message.received becomes one message.received
// event; a wrong signature or a timestamp 6 minutes old is refused and stored
// nowhere. A delivery Telnyx sends again is kept once.
func TestMODTEL01SignedReceivedBecomesOneEvent(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	marker := "Avery Sample asks about Sample v. Placeholder " + uuid.NewString()
	wh := k.fake.Received(profileID, averyNumber, firmNumber, marker)

	other := faketelnyx.Start(t)
	wrongSig, wrongTS := other.Sign(wh.Body, time.Now())
	k.want(k.postHook(wh.Body, wrongSig, wrongTS), http.StatusUnauthorized)
	oldSig, oldTS := k.fake.Sign(wh.Body, time.Now().Add(-6*time.Minute))
	k.want(k.postHook(wh.Body, oldSig, oldTS), http.StatusUnauthorized)
	k.want(k.postHook(wh.Body, "", ""), http.StatusUnauthorized)
	if n := k.moduleCount(`SELECT count(*) FROM webhook_inbox`) + k.moduleCount(`SELECT count(*) FROM staged_media`); n != 0 {
		t.Fatalf("a refused webhook left %d rows", n)
	}
	if found := k.scan(marker); len(found) != 0 {
		t.Fatalf("a refused webhook is stored in %v", found)
	}
	k.process()
	k.DeliverEvents()
	if k.cons.Count() != 0 {
		t.Fatal("a refused webhook became an event")
	}

	k.want(k.postSigned(wh), http.StatusOK)
	k.want(k.postSigned(wh), http.StatusOK) // Telnyx sends it again
	if n := k.moduleCount(`SELECT count(*) FROM webhook_inbox`); n != 1 {
		t.Fatalf("%d inbox rows for one delivery", n)
	}
	k.process()
	k.deliverAndWait(1)
	k.process()
	k.DeliverEvents()
	events := k.cons.Events()
	if len(events) != 1 {
		t.Fatalf("%d events, want 1", len(events))
	}
	ev := events[0]
	data, _ := ev["data"].(map[string]any)
	if ev["event"] != "message.received" || ev["contract"] != "sms.provider.v1" {
		t.Fatalf("event: %v", ev)
	}
	refs, isList := data["media_refs"].([]any)
	if data["provider"] != textingtelnyx.ID || data["provider_number_id"] != firmNumID || data["from_e164"] != averyNumber ||
		data["to_e164"] != firmNumber || data["body"] != marker || !isList || len(refs) != 0 || data["provider_message_id"] == "" || data["received_at"] == "" {
		t.Fatalf("data: %v", data)
	}
	if n := k.moduleCount(`SELECT count(*) FROM webhook_inbox WHERE status='processed'`); n != 1 {
		t.Fatalf("%d processed rows", n)
	}
}

// MOD-TEL-02: send posts one message with the media link and the profile id, and
// message.finalized becomes message.status delivered with the fake's cost. A 10DLC
// refusal passes through in plain words and nothing is sent again.
func TestMODTEL02SendAndFinalizedCost(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	numbers, _ := k.call("numbers", "", map[string]any{})
	list, _ := numbers.Result["numbers"].([]any)
	if !numbers.OK || len(list) != 1 || list[0].(map[string]any)["provider_number_id"] != firmNumID || list[0].(map[string]any)["e164"] != firmNumber {
		t.Fatalf("numbers: %+v", numbers)
	}

	share := testShareLink()
	requestID := uuid.NewString()
	input := map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Your hearing in Testcounty is set. Jordan Testwell", "media": []string{share}}
	sent, r := k.call("send", requestID, input)
	if !sent.OK || sent.Result["provider_message_id"] == "" || sent.Result["status"] != "queued" {
		t.Fatalf("send: %s", r.Body)
	}
	again, _ := k.call("send", requestID, input)
	if !again.OK || again.Result["provider_message_id"] != sent.Result["provider_message_id"] {
		t.Fatalf("a repeated request_id answered differently: %+v", again)
	}
	got := k.fake.Sent()
	if len(got) != 1 {
		t.Fatalf("%d messages posted, want 1", len(got))
	}
	if m := got[0]; m.From != firmNumber || m.To != averyNumber || m.MessagingProfileID != profileID || len(m.MediaURLs) != 1 || m.MediaURLs[0] != share {
		t.Fatalf("posted: %+v", m)
	}
	if strings.Contains(r.Body, share) {
		t.Fatal("the send answer repeats the share link")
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
	k.want(k.postSigned(sentHook), http.StatusOK)
	k.want(k.postSigned(final), http.StatusOK)
	k.process()
	k.deliverAndWait(2)
	status := map[string]map[string]any{}
	for _, ev := range k.cons.Events() {
		if ev["event"] != "message.status" {
			t.Fatalf("event: %v", ev)
		}
		d := ev["data"].(map[string]any)
		status[d["status"].(string)] = d
	}
	d := status["delivered"]
	if d == nil || d["provider_message_id"] != id || d["cost"] != "0.0040" || d["currency"] != "USD" || d["error_code"] != nil || d["error_text"] != nil {
		t.Fatalf("delivered status: %v", status)
	}
	if status["sent"] == nil {
		t.Fatalf("no sent status: %v", status)
	}
	if found := k.scan(share); len(found) != 0 {
		t.Fatalf("the share link is stored in %v", found)
	}
	if strings.Contains(k.logs.String(), share) || strings.Contains(k.cons.Raw(), share) {
		t.Fatal("the share link reached a log or an event")
	}

	// A 10DLC refusal when sending: plain words, no second try.
	k.fake.RefuseNext(faketelnyx.Refusal{HTTPStatus: http.StatusBadRequest, Code: "40010", Title: "Not 10DLC registered", Detail: "The number isn't on an approved 10DLC campaign."})
	refused, _ := k.call("send", "", input)
	if refused.OK || refused.Error.Code != "invalid_input" ||
		!strings.HasPrefix(refused.Error.Message, "Telnyx hasn't approved texting for this number yet. Finish its 10DLC business texting registration in Telnyx") ||
		!strings.Contains(refused.Error.Message, "Telnyx said: Not 10DLC registered.") {
		t.Fatalf("10DLC refusal: %+v", refused)
	}
	k.process()
	if n := len(k.fake.Sent()); n != 1 {
		t.Fatalf("%d messages posted after a refusal, want 1", n)
	}

	// A 10DLC refusal Telnyx reports later: message.status failed, in plain words.
	later, _ := k.call("send", "", map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Reminder from Example Law LLC"})
	if !later.OK {
		t.Fatalf("send: %+v", later)
	}
	failed, err := k.fake.Status(telnyx.EventFinalized, later.Result["provider_message_id"].(string), "sending_failed", "", "",
		faketelnyx.Refusal{Code: "40010", Title: "Not 10DLC registered"})
	if err != nil {
		t.Fatal(err)
	}
	k.want(k.postSigned(failed), http.StatusOK)
	k.process()
	k.deliverAndWait(3)
	last := k.cons.Events()[2]["data"].(map[string]any)
	if last["status"] != "failed" || last["error_code"] != "40010" || !strings.HasPrefix(last["error_text"].(string), "Telnyx hasn't approved texting for this number yet.") {
		t.Fatalf("async 10DLC: %v", last)
	}
	k.process()
	if n := len(k.fake.Sent()); n != 2 {
		t.Fatalf("%d messages posted, want 2: nothing is sent again on its own", n)
	}

	bad, _ := k.call("send", "", map[string]any{"provider_number_id": firmNumID, "to_e164": "555-0199", "body": "x"})
	if bad.OK || bad.Error.Code != "invalid_input" || !strings.Contains(bad.Error.Message, "E.164") {
		t.Fatalf("bad number: %+v", bad)
	}
	off, _ := k.call("send", "", map[string]any{"provider_number_id": "num-not-ours", "to_e164": averyNumber, "body": "x"})
	if off.OK || off.Error.Code != "invalid_input" {
		t.Fatalf("number off the profile: %+v", off)
	}
}

// MOD-TEL-03: an inbound picture is fetched when the webhook arrives and served
// through media after the fake's link has expired. The worker runs at the default
// 15-second interval, so the copy comes from the wake at arrival.
func TestMODTEL03PictureFetchedOnArrival(t *testing.T) {
	k := installed(t, "")
	picture := bytes.Repeat([]byte("synthetic jpeg "), 20)
	link := k.fake.AddMedia("image/jpeg", picture)
	// Review P1: the picture comes from media.telnyx.com, as Telnyx serves it, and the
	// module fetches it with the allowlist as shipped.
	if !strings.HasPrefix(link, "https://media.telnyx.com/") {
		t.Fatalf("the fake's picture link isn't on media.telnyx.com: %s", link)
	}
	wh := k.fake.Received(profileID, averyNumber, firmNumber, "Here's the notice", link)
	k.want(k.postSigned(wh), http.StatusOK)
	for k.moduleCount(`SELECT count(*) FROM staged_media WHERE state='held'`) != 1 {
		time.Sleep(20 * time.Millisecond)
	}
	if k.fake.MediaFetches() != 1 {
		t.Fatalf("%d fetches", k.fake.MediaFetches())
	}
	k.fake.ExpireMedia()
	k.deliverAndWait(1)
	data := k.cons.Events()[0]["data"].(map[string]any)
	refs, _ := data["media_refs"].([]any)
	if len(refs) != 1 {
		t.Fatalf("media_refs: %v", data)
	}
	ref := refs[0].(string)
	media, _ := k.call("media", "", map[string]string{"media_ref": ref})
	body, err := base64.StdEncoding.DecodeString(media.Result["bytes_base64"].(string))
	if !media.OK || err != nil || media.Result["content_type"] != "image/jpeg" || !bytes.Equal(body, picture) {
		t.Fatalf("media: %+v", media)
	}
	if k.fake.MediaFetches() != 1 || k.moduleCount(`SELECT count(*) FROM staged_media WHERE source_url IS NOT NULL`) != 0 {
		t.Fatal("the Telnyx link was used or kept after the copy")
	}
	if found := k.scan(strings.Split(link, "X-Amz-Signature=")[1]); len(found) != 0 {
		t.Fatalf("the Telnyx link is stored in %v", found)
	}

	missing, _ := k.call("media", "", map[string]string{"media_ref": "telnyx-media:" + uuid.NewString()})
	if missing.OK || missing.Error.Code != "not_found" {
		t.Fatalf("unknown ref: %+v", missing)
	}

	// A picture over the core's contract limit is answered too_large.
	k.Admin.Must(http.StatusOK, "PATCH", "/api/v1/settings/modules.contract_call_max_bytes", map[string]any{"value": 1024})
	big := k.fake.AddMedia("image/jpeg", bytes.Repeat([]byte("x"), 4096))
	k.want(k.postSigned(k.fake.Received(profileID, averyNumber, firmNumber, "A big picture", big)), http.StatusOK)
	k.deliverAndWait(2)
	bigRef := k.cons.Events()[1]["data"].(map[string]any)["media_refs"].([]any)[0].(string)
	tooBig, _ := k.call("media", "", map[string]string{"media_ref": bigRef})
	if tooBig.OK || tooBig.Error.Code != "too_large" {
		t.Fatalf("too big: %+v", tooBig)
	}

	// After retention_days the copy is deleted and media answers expired.
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE staged_media SET created_at = now() - interval '31 days' WHERE ref=$1`, ref); err != nil {
		t.Fatal(err)
	}
	if err := k.server.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	gone, _ := k.call("media", "", map[string]string{"media_ref": ref})
	if gone.OK || gone.Error.Code != "expired" || k.moduleCount(`SELECT count(*) FROM staged_media WHERE ref=$1 AND bytes IS NULL`, ref) != 1 {
		t.Fatalf("after retention: %+v", gone)
	}
}

// MOD-TEL-04: no table, log, page or response holds the API key.
func TestMODTEL04NoAPIKeyAnywhere(t *testing.T) {
	k := installed(t, "1")
	key := k.fake.APIKey()
	var seen strings.Builder
	numbers, r := k.call("numbers", "", map[string]any{})
	seen.WriteString(r.Body)
	sent, r := k.call("send", "", map[string]any{"provider_number_id": firmNumID, "to_e164": averyNumber, "body": "Hello from Riley Placeholder"})
	seen.WriteString(r.Body)
	if !numbers.OK || !sent.OK {
		t.Fatalf("numbers %+v send %+v", numbers, sent)
	}
	final, err := k.fake.Status(telnyx.EventFinalized, sent.Result["provider_message_id"].(string), "delivered", "0.0040", "USD")
	if err != nil {
		t.Fatal(err)
	}
	k.want(k.postSigned(final), http.StatusOK)
	k.deliverAndWait(1)
	token := k.ContextFor("admin", textingtelnyx.ID, "")
	for _, p := range []string{"/setup", "/numbers", "/api/setup", "/api/numbers", "/api/openapi.json"} {
		seen.WriteString(k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+p, nil, "X-Togavsu-Context-Token", token), http.StatusOK).Body)
	}
	seen.WriteString(k.Tab("admin", textingtelnyx.ID, "setup", "").Body)
	admin := k.Admin.Must(http.StatusOK, "GET", "/api/v1/modules/"+textingtelnyx.ID+"/settings", nil)
	seen.WriteString(admin.Body)
	if !strings.Contains(admin.Body, "[redacted]") {
		t.Fatalf("the admin settings read doesn't redact the key: %s", admin.Body)
	}

	// A refused key: Telnyx says no, and the answer and log still hold no key.
	wrong := "KEY" + strings.ReplaceAll(uuid.NewString(), "-", "")
	k.Admin.Must(http.StatusOK, "PUT", "/api/v1/modules/"+textingtelnyx.ID+"/settings", map[string]string{"telnyx_api_key": wrong})
	refused, r := k.call("numbers", "", map[string]any{})
	seen.WriteString(r.Body)
	if refused.OK || !strings.Contains(refused.Error.Message, "Telnyx refused the API key") {
		t.Fatalf("refused key: %+v", refused)
	}
	seen.WriteString(k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+"/numbers", nil, "X-Togavsu-Context-Token", token), http.StatusOK).Body)

	for _, secret := range []string{key, wrong} {
		if found := k.scan(secret); len(found) != 0 {
			t.Errorf("an API key is stored in %v", found)
		}
		for name, text := range map[string]string{"module log": k.logs.String(), "pages and responses": seen.String(), "events": k.cons.Raw()} {
			if strings.Contains(text, secret) {
				t.Errorf("an API key is in the %s", name)
			}
		}
	}
}

// The setup tab and its numbers page open in the core's frame for an admin, carry
// no forms but the setup bar's and Customize forms (which post only to the module's
// layout handler) and only links that work, and are refused to everyone else. Each has
// a JSON endpoint.
func TestSetupPagesAdminOnly(t *testing.T) {
	k := installed(t, "")
	k.stopWorker()
	tab := k.want(k.Tab("admin", textingtelnyx.ID, "setup", ""), http.StatusOK)
	for _, want := range []string{"Telnyx setup", textingtelnyx.HookPath, "Telnyx API key", "Saved", profileID, "Admin, Modules, Telnyx texting, Settings", "Default 15.", "Default 30."} {
		if !strings.Contains(tab.Body, want) {
			t.Errorf("setup page lacks %q", want)
		}
	}
	if strings.Contains(tab.Body, "javascript:") {
		t.Error("the setup page has a script link")
	}
	forms := regexp.MustCompile(`<form[^>]*>`).FindAllString(tab.Body, -1)
	for _, f := range forms {
		if !strings.Contains(f, `action="`+textingtelnyx.Prefix+`/layout/`) {
			t.Errorf("the setup page has a form other than the layout controls: %s", f)
		}
	}
	links := regexp.MustCompile(`href="(/m/texting-telnyx/[^"]+)"`).FindAllStringSubmatch(tab.Body, -1)
	if len(links) == 0 {
		t.Fatal("the setup page links nowhere")
	}
	for _, m := range links {
		page := k.want(k.Admin.Raw("GET", html.UnescapeString(m[1]), nil), http.StatusOK)
		if strings.Contains(m[1], "/numbers") && !strings.Contains(html.UnescapeString(page.Body), firmNumber) {
			t.Errorf("the numbers page lacks the firm number: %s", page.Body)
		}
	}

	token := k.ContextFor("admin", textingtelnyx.ID, "")
	setup := k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+"/api/setup", nil, "X-Togavsu-Context-Token", token), http.StatusOK)
	var view struct {
		WebhookPath string `json:"webhook_path"`
		Settings    []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
			Saved bool   `json:"saved"`
			Help  string `json:"help"`
		} `json:"settings"`
	}
	if err := json.Unmarshal([]byte(setup.Body), &view); err != nil || view.WebhookPath != textingtelnyx.HookPath || len(view.Settings) != 5 {
		t.Fatalf("setup JSON: %s", setup.Body)
	}
	for _, s := range view.Settings {
		if s.Help == "" || (s.Key == "telnyx_api_key" && (s.Value != "" || !s.Saved)) {
			t.Errorf("setting %+v", s)
		}
	}
	api := k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+"/api/numbers", nil, "X-Togavsu-Context-Token", token), http.StatusOK)
	if !strings.Contains(api.Body, firmNumID) {
		t.Fatalf("numbers JSON: %s", api.Body)
	}
	doc := k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+"/api/openapi.json", nil, "X-Togavsu-Context-Token", token), http.StatusOK)
	if !strings.Contains(doc.Body, `"url":"/m/texting-telnyx"`) {
		t.Errorf("openapi lacks the module's server address")
	}
	for _, p := range []string{`"/api/setup"`, `"/api/numbers"`} {
		if !strings.Contains(doc.Body, p) {
			t.Errorf("openapi lacks %s", p)
		}
	}

	for _, role := range []string{"attorney", "staff"} {
		other := k.ContextFor(role, textingtelnyx.ID, "")
		for _, p := range []string{"/setup", "/numbers", "/api/setup", "/api/numbers"} {
			r := k.As(role).Raw("GET", textingtelnyx.Prefix+p, nil, "X-Togavsu-Context-Token", other)
			if r.Code != http.StatusNotFound || strings.Contains(r.Body, profileID) {
				t.Errorf("%s %s: %d", role, p, r.Code)
			}
		}
	}

	// A wrong profile id shows a plain sentence, not raw JSON.
	k.Admin.Must(http.StatusOK, "PUT", "/api/v1/modules/"+textingtelnyx.ID+"/settings", map[string]string{"messaging_profile_id": "profile-unknown"})
	page := k.want(k.Admin.Raw("GET", textingtelnyx.Prefix+"/numbers", nil, "X-Togavsu-Context-Token", token), http.StatusOK)
	if !strings.Contains(page.Body, "Telnyx can&#39;t find the messaging profile.") || strings.Contains(page.Body, "{") {
		t.Fatalf("numbers page with a wrong profile: %s", page.Body)
	}
}
