package acceptance

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"testing"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/google/uuid"
)

// receivePicture sends a signed message.received with one picture and returns its
// media ref once the module has copied it and the event has gone out.
func (k *kit) receivePicture(picture []byte, events int) string {
	k.t.Helper()
	link := k.fake.AddMedia("image/jpeg", picture)
	k.want(k.postSigned(k.fake.Received(profileID, averyNumber, firmNumber, "A picture", link)), http.StatusOK)
	k.deliverAndWait(events)
	refs, _ := k.cons.Events()[events-1]["data"].(map[string]any)["media_refs"].([]any)
	if len(refs) != 1 {
		k.t.Fatalf("media_refs: %v", k.cons.Events()[events-1])
	}
	return refs[0].(string)
}

func (k *kit) wantFile(a contractAnswer, picture []byte) {
	k.t.Helper()
	got, _ := a.Result["bytes_base64"].(string)
	body, err := base64.StdEncoding.DecodeString(got)
	if !a.OK || err != nil || !bytes.Equal(body, picture) {
		k.t.Fatalf("media did not answer with the file: %+v", a)
	}
}

// A lost media answer loses nothing: a replay of the same request_id, and any later
// call, still answers with the file until texting confirms with media_filed. After
// media_filed the copy is gone and media answers expired, a replay included.
func TestMediaKeptUntilMediaFiled(t *testing.T) {
	k := installed(t, "")
	picture := bytes.Repeat([]byte("synthetic jpeg "), 40)
	ref := k.receivePicture(picture, 1)

	requestID := uuid.NewString()
	first, _ := k.call("media", requestID, map[string]string{"media_ref": ref})
	k.wantFile(first, picture)
	// The answer is lost on the way: texting tries the same request again, then a new one.
	replay, _ := k.call("media", requestID, map[string]string{"media_ref": ref})
	k.wantFile(replay, picture)
	again, _ := k.call("media", "", map[string]string{"media_ref": ref})
	k.wantFile(again, picture)
	if k.moduleCount(`SELECT count(*) FROM staged_media WHERE ref=$1 AND bytes IS NOT NULL`, ref) != 1 {
		t.Fatal("the copy went before media_filed")
	}

	filed, _ := k.call("media_filed", "", map[string]string{"media_ref": ref})
	if !filed.OK || len(filed.Result) != 0 {
		t.Fatalf("media_filed: %+v", filed)
	}
	if k.moduleCount(`SELECT count(*) FROM staged_media WHERE ref=$1 AND bytes IS NULL AND state='expired'`, ref) != 1 {
		t.Fatal("media_filed left the copy")
	}
	for _, id := range []string{requestID, ""} {
		gone, _ := k.call("media", id, map[string]string{"media_ref": ref})
		if gone.OK || gone.Error.Code != "expired" {
			t.Fatalf("media after media_filed (request %q): %+v", id, gone)
		}
	}
}

// media_filed is idempotent: a repeat, a ref the module never held and a ref already
// deleted by the retention sweep all answer ok and change nothing else.
func TestMediaFiledIdempotent(t *testing.T) {
	k := installed(t, "")
	keep := bytes.Repeat([]byte("kept picture "), 30)
	keepRef := k.receivePicture(keep, 1)
	swept := bytes.Repeat([]byte("swept picture "), 30)
	sweptRef := k.receivePicture(swept, 2)

	for i := 0; i < 2; i++ {
		a, _ := k.call("media_filed", "", map[string]string{"media_ref": keepRef})
		if !a.OK {
			t.Fatalf("media_filed try %d: %+v", i, a)
		}
	}
	unknown, _ := k.call("media_filed", "", map[string]string{"media_ref": "telnyx-media:" + uuid.NewString()})
	if !unknown.OK {
		t.Fatalf("unknown ref: %+v", unknown)
	}
	if k.moduleCount(`SELECT count(*) FROM staged_media`) != 2 {
		t.Fatal("media_filed for an unknown ref added a row")
	}
	// The sweep deletes the other copy, which texting never confirmed.
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE staged_media SET created_at = now() - interval '31 days' WHERE ref=$1`, sweptRef); err != nil {
		t.Fatal(err)
	}
	if err := k.server.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	afterSweep, _ := k.call("media_filed", "", map[string]string{"media_ref": sweptRef})
	if !afterSweep.OK {
		t.Fatalf("media_filed after the sweep: %+v", afterSweep)
	}
	empty, _ := k.call("media_filed", "", map[string]string{"media_ref": " "})
	if empty.OK || empty.Error.Code != "invalid_input" {
		t.Fatalf("empty ref: %+v", empty)
	}
	for _, ref := range []string{keepRef, sweptRef} {
		gone, _ := k.call("media", "", map[string]string{"media_ref": ref})
		if gone.OK || gone.Error.Code != "expired" {
			t.Fatalf("media for %s: %+v", ref, gone)
		}
	}
}

// The retention sweep still deletes a copy texting never confirmed, and a younger one
// stays.
func TestRetentionSweepDeletesUnconfirmedCopy(t *testing.T) {
	k := installed(t, "")
	old := bytes.Repeat([]byte("old picture "), 30)
	oldRef := k.receivePicture(old, 1)
	young := bytes.Repeat([]byte("young picture "), 30)
	youngRef := k.receivePicture(young, 2)
	if _, err := k.ModuleDB(textingtelnyx.ID).Exec(`UPDATE staged_media SET created_at = now() - interval '31 days' WHERE ref=$1`, oldRef); err != nil {
		t.Fatal(err)
	}
	if err := k.server.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	gone, _ := k.call("media", "", map[string]string{"media_ref": oldRef})
	if gone.OK || gone.Error.Code != "expired" || k.moduleCount(`SELECT count(*) FROM staged_media WHERE ref=$1 AND bytes IS NULL`, oldRef) != 1 {
		t.Fatalf("old copy: %+v", gone)
	}
	kept, _ := k.call("media", "", map[string]string{"media_ref": youngRef})
	k.wantFile(kept, young)
}

// too_large compares the encoded answer, base64 and JSON envelope included, with the
// core's contract limit. A file just under the limit in raw bytes is too large once
// encoded, both when it comes in and when the limit is lowered after it was copied.
func TestMediaTooLargeOnEncodedSize(t *testing.T) {
	k := installed(t, "")
	const limit = 12000
	held := bytes.Repeat([]byte("h"), limit-100)
	heldRef := k.receivePicture(held, 1)
	ok, _ := k.call("media", "", map[string]string{"media_ref": heldRef})
	k.wantFile(ok, held)

	k.Admin.Must(http.StatusOK, "PATCH", "/api/v1/settings/modules.contract_call_max_bytes", map[string]any{"value": limit})
	// Copied under the old limit; its raw size is under the new limit, its answer isn't.
	big, r := k.call("media", "", map[string]string{"media_ref": heldRef})
	if big.OK || big.Error.Code != "too_large" || r.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("held file over the limit once encoded: %d %+v", r.Code, big)
	}
	// Coming in now: raw size under the limit, encoded over it.
	newRef := k.receivePicture(bytes.Repeat([]byte("n"), limit-100), 2)
	fresh, _ := k.call("media", "", map[string]string{"media_ref": newRef})
	if fresh.OK || fresh.Error.Code != "too_large" {
		t.Fatalf("new file over the limit once encoded: %+v", fresh)
	}
	// A file whose whole answer fits is still served.
	small := bytes.Repeat([]byte("s"), 6000)
	smallRef := k.receivePicture(small, 3)
	fits, _ := k.call("media", "", map[string]string{"media_ref": smallRef})
	k.wantFile(fits, small)
}
