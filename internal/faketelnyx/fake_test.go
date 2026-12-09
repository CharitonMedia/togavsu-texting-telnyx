package faketelnyx

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
)

func TestFakeRefusesOtherHosts(t *testing.T) {
	f := Start(t)
	if _, err := f.Client().Get("https://api.telnyx.com/v2/messages"); err == nil || !strings.Contains(err.Error(), "refuse host") {
		t.Fatalf("a real Telnyx host was reached: %v", err)
	}
	if !HostAllowed("127.0.0.1:9", "localhost:9") || HostAllowed("127.0.0.1:9", "127.0.0.1:10") || HostAllowed("127.0.0.1:9", "api.telnyx.com:9") {
		t.Fatal("host twin rule")
	}
}

func TestFakeNumbersSendAndWebhooks(t *testing.T) {
	f := Start(t)
	f.SetPageSize(1)
	f.AddNumber("profile-sample", "num-1", "+15555550100")
	f.AddNumber("profile-sample", "num-2", "+15555550101")
	c := f.Client()
	get := func(path, key string) (*http.Response, []byte) {
		req, _ := http.NewRequest(http.MethodGet, f.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}
	if resp, _ := get("/v2/messaging_profiles/profile-sample/phone_numbers?page[number]=1", "wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key: %d", resp.StatusCode)
	}
	resp, b := get("/v2/messaging_profiles/profile-sample/phone_numbers?page[number]=2&page[size]=1", f.APIKey())
	var page struct {
		Data []struct{ ID, PhoneNumber string } `json:"data"`
		Meta struct {
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(b, &page); err != nil || resp.StatusCode != http.StatusOK || page.Meta.TotalPages != 2 || len(page.Data) != 1 {
		t.Fatalf("page 2: %d %s", resp.StatusCode, b)
	}
	post := func(body string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodPost, f.URL+"/v2/messages", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.APIKey())
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	code, b := post(`{"from":"+15555550100","to":"+15555550199","text":"Hello Avery","messaging_profile_id":"profile-sample","media_urls":["https://core.example/share/1"]}`)
	var sent struct {
		Data telnyx.Message `json:"data"`
	}
	if err := json.Unmarshal(b, &sent); err != nil || code != http.StatusOK || sent.Data.ID == "" {
		t.Fatalf("send: %d %s", code, b)
	}
	if got := f.Sent(); len(got) != 1 || got[0].MediaURLs[0] != "https://core.example/share/1" || got[0].MessagingProfileID != "profile-sample" {
		t.Fatalf("sent: %+v", got)
	}
	f.RefuseNext(Refusal{HTTPStatus: http.StatusBadRequest, Code: "40010", Title: "Not 10DLC registered"})
	if code, b := post(`{"from":"+15555550100","to":"+15555550199","text":"x","messaging_profile_id":"profile-sample"}`); code != http.StatusBadRequest || !bytes.Contains(b, []byte("40010")) {
		t.Fatalf("refusal: %d %s", code, b)
	}
	if code, _ := post(`{"from":"+15555550177","to":"+15555550199","text":"x","messaging_profile_id":"profile-sample"}`); code == http.StatusOK {
		t.Fatal("a number off the profile sent")
	}
	wh, err := f.Status(telnyx.EventFinalized, sent.Data.ID, "delivered", "0.0040", "USD")
	if err != nil {
		t.Fatal(err)
	}
	sig, ts := f.Sign(wh.Body, time.Now())
	pub, err := telnyx.ParsePublicKey(f.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := telnyx.Verify(pub, wh.Body, sig, ts, time.Now()); err != nil {
		t.Fatalf("the fake's signature: %v", err)
	}
	env, _ := telnyx.ParseEnvelope(wh.Body)
	msg, _ := telnyx.ParseMessage(env.Data.Payload)
	if amount, cur := msg.CostAmount(); env.Data.EventType != telnyx.EventFinalized || amount != "0.0040" || cur != "USD" || msg.FirstTo().Status != "delivered" {
		t.Fatalf("finalized: %s", wh.Body)
	}
}

func TestFakeMediaExpires(t *testing.T) {
	f := Start(t)
	link := f.AddMedia("image/jpeg", []byte("synthetic picture"))
	c := f.Client()
	resp, err := c.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(b) != "synthetic picture" || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("fresh link: %d %q", resp.StatusCode, b)
	}
	if !strings.HasPrefix(link, "https://"+MediaHost+"/") {
		t.Fatalf("media link not on %s: %s", MediaHost, link)
	}
	if _, err := c.Get("https://example.com/"); err == nil {
		t.Fatal("the fake's client reached another host")
	}
	if resp, _ := c.Get(strings.Split(link, "?")[0] + "?X-Amz-Signature=wrong"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong signature: %d", resp.StatusCode)
	}
	f.ExpireMedia()
	if resp, _ := c.Get(link); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expired link: %d", resp.StatusCode)
	}
	if f.MediaFetches() != 1 {
		t.Fatalf("fetches %d", f.MediaFetches())
	}
}
