package textingtelnyx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func limit(n int64) func(context.Context) (int64, error) {
	return func(context.Context) (int64, error) { return n, nil }
}

func TestMediaHostAllowlist(t *testing.T) {
	srv := New(Config{})
	for _, tc := range []struct {
		link    string
		allowed bool
	}{
		{"https://api.telnyx.com/v2/media/abc", true}, {"https://API.TELNYX.COM/v2/media/abc", true},
		{"https://api.telnyx.com:443/v2/media/abc", true},
		{"http://api.telnyx.com/v2/media/abc", false}, {"https://api.telnyx.com.evil.example/x", false},
		{"https://evilapi.telnyx.com/x", false}, {"https://api.telnyx.com:8443/x", false},
		{"https://user:pass@api.telnyx.com/x", false}, {"file:///x", false}, {"", false},
	} {
		if got := srv.mediaHostAllowed(tc.link); got != tc.allowed {
			t.Errorf("%q allowed=%t", tc.link, got)
		}
	}
	fake := New(Config{MediaOrigins: []string{"http://127.0.0.1:12345"}})
	if !fake.mediaHostAllowed("http://127.0.0.1:12345/media/1") || fake.mediaHostAllowed("https://api.telnyx.com/x") || fake.mediaHostAllowed("http://127.0.0.1:12346/media/1") {
		t.Fatal("test origins did not replace the manifest hosts")
	}
}

// Inbound media links are presigned: the API key never goes with them, a redirect
// off the allowed hosts is refused, and an expired link is marked expired.
func TestFetchMediaMODTEL03(t *testing.T) {
	fake := faketelnyx.Start(t)
	srv := New(Config{HTTP: fake.Client(), MediaOrigins: []string{fake.URL}})
	link := fake.AddMedia("image/jpeg", []byte("synthetic picture"))
	ct, body, state, err := srv.fetchMedia(context.Background(), link, 1024)
	if err != nil || state != mediaHeld || ct != "image/jpeg" || string(body) != "synthetic picture" {
		t.Fatalf("fetch: %q %q %q %v", ct, body, state, err)
	}
	for _, r := range fake.Requests() {
		if r.Header.Get("Authorization") != "" {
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

func TestFetchMediaRefusesCrossHostRedirect(t *testing.T) {
	escaped := false
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { escaped = true }))
	defer evil.Close()
	trusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, evil.URL, http.StatusFound) }))
	defer trusted.Close()
	srv := New(Config{MediaOrigins: []string{trusted.URL}})
	if _, _, _, err := srv.fetchMedia(context.Background(), trusted.URL+"/media/1", 1024); err == nil || escaped {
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
