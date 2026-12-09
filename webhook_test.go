package textingtelnyx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/google/uuid"
)

// settingsCore is a stand-in core that answers only the module's settings read.
func settingsCore(t *testing.T, values map[string]string) *httptest.Server {
	t.Helper()
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/modules/"+ID+"/settings" {
			http.NotFound(w, r)
			return
		}
		var rows []map[string]string
		for k, v := range values {
			rows = append(rows, map[string]string{"key": k, "value": v})
		}
		_ = json.NewEncoder(w).Encode(rows)
	}))
	t.Cleanup(core.Close)
	return core
}

// MOD-TEL-01: a wrong signature, a 6-minute-old timestamp or a missing header is
// refused before the module stores anything. The server has no database, so a
// webhook that got as far as storing answers 500 instead of 401.
func TestTelnyxHookRefusesBeforeStoringMODTEL01(t *testing.T) {
	fake := faketelnyx.Start(t)
	other := faketelnyx.Start(t)
	now := time.Now()
	core := settingsCore(t, map[string]string{"webhook_public_key": fake.PublicKey()})
	srv := New(Config{Core: core.URL, Now: func() time.Time { return now }})
	wh := fake.Received("profile-sample", "+15555550199", "+15555550100", "Hello from Avery Sample")
	post := func(body []byte, sig, ts string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/hooks/telnyx", strings.NewReader(string(body)))
		if sig != "" {
			r.Header.Set("Telnyx-Signature-Ed25519", sig)
		}
		if ts != "" {
			r.Header.Set("Telnyx-Timestamp", ts)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}
	sig, ts := fake.Sign(wh.Body, now)
	if w := post(wh.Body, sig, ts); w.Code != http.StatusInternalServerError {
		t.Fatalf("a good webhook didn't reach the store: %d %s", w.Code, w.Body)
	}
	wrongSig, _ := other.Sign(wh.Body, now)
	oldSig, oldTS := fake.Sign(wh.Body, now.Add(-6*time.Minute))
	for name, c := range map[string][3]string{
		"wrong signature":   {string(wh.Body), wrongSig, ts},
		"6 minutes old":     {string(wh.Body), oldSig, oldTS},
		"changed body":      {string(wh.Body) + " ", sig, ts},
		"moved timestamp":   {string(wh.Body), sig, strconv.FormatInt(now.Unix()+1, 10)},
		"no signature":      {string(wh.Body), "", ts},
		"no timestamp":      {string(wh.Body), sig, ""},
		"garbage signature": {string(wh.Body), "%%%", ts},
	} {
		if w := post([]byte(c[0]), c[1], c[2]); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "bad_signature") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	unset := New(Config{Core: settingsCore(t, map[string]string{}).URL, Now: func() time.Time { return now }})
	r := httptest.NewRequest(http.MethodPost, "/hooks/telnyx", strings.NewReader(string(wh.Body)))
	r.Header.Set("Telnyx-Signature-Ed25519", sig)
	r.Header.Set("Telnyx-Timestamp", ts)
	w := httptest.NewRecorder()
	unset.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "Admin, Modules, Telnyx texting, Settings") {
		t.Fatalf("no public key: %d %s", w.Code, w.Body)
	}
}

func TestTimestampedCoreRequests(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	secret := uuid.NewString()
	srv := New(Config{WebhookSecret: secret, Now: func() time.Time { return now }})
	for _, path := range []string{"/events"} {
		t.Run(path, func(t *testing.T) {
			body := `{"request_id":"` + uuid.NewString() + `","input":{}}`
			for _, tc := range []struct {
				name   string
				at     time.Time
				mutate func(http.Header, *string)
				status int
			}{
				{name: "fresh", at: now, status: http.StatusOK},
				{name: "stale", at: now.Add(-6 * time.Minute), status: http.StatusUnauthorized},
				{name: "future", at: now.Add(6 * time.Minute), status: http.StatusUnauthorized},
				{name: "changed_body", at: now, status: http.StatusUnauthorized, mutate: func(_ http.Header, body *string) { *body += " " }},
				{name: "mismatched_header", at: now, status: http.StatusUnauthorized, mutate: func(h http.Header, _ *string) {
					h.Set(modulekit.TimestampHeader, strconv.FormatInt(now.Add(time.Second).Unix(), 10))
				}},
				{name: "refreshed_header_cannot_revive_stale_signature", at: now.Add(-6 * time.Minute), status: http.StatusUnauthorized, mutate: func(h http.Header, _ *string) {
					h.Set(modulekit.TimestampHeader, strconv.FormatInt(now.Unix(), 10))
				}},
				{name: "wrong_secret", at: now, status: http.StatusUnauthorized, mutate: func(h http.Header, _ *string) {
					h.Set(modulekit.SignatureHeader, modulekit.SignTimestampedWebhook(uuid.NewString(), now, []byte(body)))
				}},
				{name: "missing_signature", at: now, status: http.StatusUnauthorized, mutate: func(h http.Header, _ *string) { h.Del(modulekit.SignatureHeader) }},
			} {
				t.Run(tc.name, func(t *testing.T) {
					raw := body
					h := modulekit.SignWebhookHeaders(secret, tc.at, []byte(raw))
					if tc.mutate != nil {
						tc.mutate(h, &raw)
					}
					r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(raw))
					r.Header = h
					w := httptest.NewRecorder()
					srv.Handler().ServeHTTP(w, r)
					if w.Code != tc.status {
						t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
					}
				})
			}
		})
	}
}

// Contract calls follow the broker rules: both signatures, the sender bound to the
// consumer header, never the core, and the contract and operation matching the path.
func TestContractCallChecks(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	secret := uuid.NewString()
	srv := New(Config{WebhookSecret: secret, Now: func() time.Time { return now }})
	body := []byte(`{"request_id":"` + uuid.NewString() + `","input":{}}`)
	headers := func(sender, contract, op, consumer string, at time.Time, b []byte) http.Header {
		h := modulekit.SignWebhookSenderHeaders(secret, at, sender, b)
		if sender == "core" {
			h = modulekit.SignCoreWebhookHeaders(secret, at, b)
		}
		h.Set("X-Togavsu-Contract", contract)
		h.Set("X-Togavsu-Contract-Operation", op)
		h.Set("X-Togavsu-Contract-Consumer", consumer)
		h.Set("Content-Type", "application/json")
		return h
	}
	for _, tc := range []struct {
		name   string
		h      http.Header
		body   []byte
		status int
		code   string
	}{
		{"fresh", headers("texting", "sms.provider.v1", "numbers", "texting", now, body), body, http.StatusOK, "unavailable"},
		{"stale", headers("texting", "sms.provider.v1", "numbers", "texting", now.Add(-6*time.Minute), body), body, http.StatusUnauthorized, "bad_signature"},
		{"core as sender", headers("core", "sms.provider.v1", "numbers", "core", now, body), body, http.StatusUnauthorized, "bad_signature"},
		{"sender not the consumer", headers("texting", "sms.provider.v1", "numbers", "other", now, body), body, http.StatusUnauthorized, "bad_signature"},
		{"other contract", headers("texting", "phone.provider.v1", "numbers", "texting", now, body), body, http.StatusUnauthorized, "bad_signature"},
		{"other operation", headers("texting", "sms.provider.v1", "send", "texting", now, body), body, http.StatusUnauthorized, "bad_signature"},
		{"v1 only", modulekit.SignWebhookHeaders(secret, now, body), body, http.StatusUnauthorized, "bad_signature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/contracts/sms/numbers", strings.NewReader(string(tc.body)))
			r.Header = tc.h
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
	extra := []byte(`{"request_id":"` + uuid.NewString() + `","input":{},"x":1}`)
	r := httptest.NewRequest(http.MethodPost, "/contracts/sms/numbers", strings.NewReader(string(extra)))
	r.Header = headers("texting", "sms.provider.v1", "numbers", "texting", now, extra)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "invalid_input") {
		t.Fatalf("an unknown outer field: %d %s", w.Code, w.Body)
	}
}
