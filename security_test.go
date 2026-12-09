package textingtelnyx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func limit(n int64) func(context.Context) (int64, error) {
	return func(context.Context) (int64, error) { return n, nil }
}

// MOD-TEL-03 (review P1): the shipped allowlist is the manifest's two hosts, HTTPS
// on 443 only. media.telnyx.com, where Telnyx serves inbound MMS pictures, is on it.
func TestMediaHostAllowlistMODTEL03(t *testing.T) {
	srv := New(Config{})
	for _, tc := range []struct {
		link    string
		allowed bool
	}{
		{"https://media.telnyx.com/abc123/image.jpg", true}, {"https://MEDIA.TELNYX.COM/abc123/image.jpg", true},
		{"https://media.telnyx.com:443/abc123/image.jpg", true},
		{"https://api.telnyx.com/v2/media/abc", true}, {"https://API.TELNYX.COM/v2/media/abc", true},
		{"https://api.telnyx.com:443/v2/media/abc", true},
		{"http://media.telnyx.com/abc123/image.jpg", false}, {"https://media.telnyx.com:8443/x", false},
		{"https://media.telnyx.com.evil.example/x", false}, {"https://evilmedia.telnyx.com/x", false},
		{"https://user:pass@media.telnyx.com/x", false},
		{"http://api.telnyx.com/v2/media/abc", false}, {"https://api.telnyx.com.evil.example/x", false},
		{"https://evilapi.telnyx.com/x", false}, {"https://api.telnyx.com:8443/x", false},
		{"https://user:pass@api.telnyx.com/x", false}, {"https://telnyx.com/x", false},
		{"https://media.example/x", false}, {"http://127.0.0.1:12345/media/1", false},
		{"file:///x", false}, {"", false},
	} {
		if got := srv.mediaHostAllowed(tc.link); got != tc.allowed {
			t.Errorf("%q allowed=%t", tc.link, got)
		}
	}
}

// MOD-TEL-03 (review P1): an inbound picture on https://media.telnyx.com is fetched
// with the allowlist as shipped. The link is presigned: the API key never goes with
// it, and an expired link is marked expired.
func TestFetchMediaMODTEL03(t *testing.T) {
	fake := faketelnyx.Start(t)
	srv := New(Config{HTTP: fake.Client()})
	link := fake.AddMedia("image/jpeg", []byte("synthetic picture"))
	if !strings.HasPrefix(link, "https://media.telnyx.com/") {
		t.Fatalf("the fake's media link isn't on media.telnyx.com: %s", link)
	}
	ct, body, state, err := srv.fetchMedia(context.Background(), link, 1024)
	if err != nil || state != mediaHeld || ct != "image/jpeg" || string(body) != "synthetic picture" {
		t.Fatalf("fetch: %q %q %q %v", ct, body, state, err)
	}
	if len(fake.Requests()) == 0 {
		t.Fatal("the fake recorded no media request")
	}
	for _, r := range fake.Requests() {
		if r.Header.Get("Authorization") != "" || strings.Contains(strings.Join(r.Header.Values("Authorization"), ""), fake.APIKey()) {
			t.Fatal("a media fetch sent an Authorization header")
		}
	}
	if _, body, state, err := srv.fetchMedia(context.Background(), link, 4); err != nil || state != mediaTooLarge || body != nil {
		t.Fatalf("over the limit: %q %v", state, err)
	}
	fake.ExpireMedia()
	if _, _, state, err := srv.fetchMedia(context.Background(), link, 1024); err != nil || state != mediaExpired {
		t.Fatalf("expired: %q %v", state, err)
	}
	if _, _, state, err := srv.fetchMedia(context.Background(), "https://media.example/x", 1024); err != nil || state != mediaExpired {
		t.Fatalf("a link off the allowed hosts: %q %v", state, err)
	}
}

// A media.telnyx.com link that redirects to another host is refused by the module,
// even when the transport could reach that host.
func TestFetchMediaRefusesCrossHostRedirect(t *testing.T) {
	escaped := false
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { escaped = true }))
	defer evil.Close()
	fake := faketelnyx.Start(t)
	srv := New(Config{HTTP: fake.Client(evil.URL)})
	link := fake.RedirectingMedia(evil.URL + "/stolen")
	if _, _, _, err := srv.fetchMedia(context.Background(), link, 1024); err == nil || escaped {
		t.Fatal("a cross-host redirect was followed")
	}
}

func TestMediaLimitFailsClosed(t *testing.T) {
	srv := New(Config{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/settings/modules.contract_call_max_bytes" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		return nil, errors.New("core unavailable")
	})}})
	if _, err := srv.mediaByteLimit(context.Background(), "image/jpeg"); err == nil {
		t.Fatal("an unreadable core limit did not fail closed")
	}
	if body, err := readBounded(strings.NewReader("abcdef"), 5); err == nil || body != nil {
		t.Fatal("a cut-off body came back as success")
	}
	srv.c.ContractCallMaxBytes = limit(10)
	if n, err := srv.mediaByteLimit(context.Background(), "image/jpeg"); err != nil || n != 0 {
		t.Fatalf("a tiny limit: %d %v", n, err)
	}
}

// MOD-TEL-04: a refused key's answer never repeats the key or the Telnyx request.
func TestRefusedKeyAnswerHoldsNoKeyMODTEL04(t *testing.T) {
	fake := faketelnyx.Start(t)
	key := "KEY" + strings.Repeat("x", 20)
	core := settingsCore(t, map[string]string{"telnyx_api_key": key, "messaging_profile_id": "profile-sample"})
	srv := New(Config{Core: core.URL, TelnyxAPIBase: fake.URL, HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if faketelnyx.HostAllowed(strings.TrimPrefix(core.URL, "http://"), r.URL.Host) {
			return http.DefaultTransport.RoundTrip(r)
		}
		return fake.Client().Transport.RoundTrip(r)
	})}})
	_, err := srv.ListNumbers(context.Background())
	out := srv.contractResult(nil, err)
	text := strings.ToLower(contractMessage(out))
	if !strings.Contains(text, "refused the api key") || strings.Contains(text, strings.ToLower(key)) || strings.Contains(err.Error(), key) {
		t.Fatalf("answer: %q (%v)", text, err)
	}
}

// MOD-TEL-02 (review P2): a 10DLC refusal at send time answers invalid_input in
// plain words, as docs/SPEC.md records, since sms.provider.v1 has no code of its own.
func TestTenDLCRefusalCodeDocumentedMODTEL02(t *testing.T) {
	srv := New(Config{})
	out := srv.contractResult(nil, &telnyxAPIError{Status: http.StatusBadRequest, Errors: []telnyx.APIError{{Code: json.RawMessage(`"40010"`), Title: "Not 10DLC registered"}}})
	e, _ := out["error"].(map[string]string)
	if out["ok"] != false || e["code"] != "invalid_input" || !strings.Contains(e["message"], "10DLC business texting registration") {
		t.Fatalf("10DLC refusal: %v", out)
	}
	spec, err := os.ReadFile("docs/SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spec), "**A 10DLC refusal at send time.**") || !strings.Contains(string(spec), "the send answers `invalid_input`") {
		t.Fatal("docs/SPEC.md doesn't record the 10DLC refusal's code")
	}
}
