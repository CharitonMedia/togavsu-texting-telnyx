package telnyx

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func keys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

// MOD-TEL-01: the signature covers "timestamp|body" and the timestamp must be
// within 5 minutes either way.
func TestVerifyMODTEL01(t *testing.T) {
	pub, priv := keys(t)
	now := time.Now()
	body := []byte(`{"data":{"event_type":"message.received"}}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := Sign(priv, body, ts)
	if err := Verify(pub, body, sig, ts, now); err != nil {
		t.Fatalf("good signature: %v", err)
	}
	if err := Verify(pub, append(body, ' '), sig, ts, now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("changed body: %v", err)
	}
	other, _ := keys(t)
	if err := Verify(other, body, sig, ts, now); !errors.Is(err, ErrBadSignature) {
		t.Errorf("other key: %v", err)
	}
	old := strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10)
	if err := Verify(pub, body, Sign(priv, body, old), old, now); !errors.Is(err, ErrStale) {
		t.Errorf("6 minutes old: %v", err)
	}
	ahead := strconv.FormatInt(now.Add(6*time.Minute).Unix(), 10)
	if err := Verify(pub, body, Sign(priv, body, ahead), ahead, now); !errors.Is(err, ErrStale) {
		t.Errorf("6 minutes ahead: %v", err)
	}
	edge := strconv.FormatInt(now.Add(-4*time.Minute).Unix(), 10)
	if err := Verify(pub, body, Sign(priv, body, edge), edge, now); err != nil {
		t.Errorf("4 minutes old: %v", err)
	}
	if err := Verify(pub, body, "", ts, now); !errors.Is(err, ErrNoSignature) {
		t.Errorf("no signature: %v", err)
	}
	if err := Verify(pub, body, sig, "soon", now); !errors.Is(err, ErrBadTimestamp) {
		t.Errorf("bad timestamp: %v", err)
	}
	if err := Verify(pub, body, "%%%", ts, now); !errors.Is(err, ErrUnreadableSig) {
		t.Errorf("unreadable signature: %v", err)
	}
	if err := Verify(nil, body, sig, ts, now); !errors.Is(err, ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestParsePublicKey(t *testing.T) {
	pub, _ := keys(t)
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	for name, text := range map[string]string{
		"raw base64": base64.StdEncoding.EncodeToString(pub),
		"unpadded":   base64.RawStdEncoding.EncodeToString(pub),
		"spaces":     "  " + base64.StdEncoding.EncodeToString(pub) + "\n",
		"der base64": base64.StdEncoding.EncodeToString(der),
		"pem":        pemText,
	} {
		got, err := ParsePublicKey(text)
		if err != nil || !got.Equal(pub) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParsePublicKey(""); !errors.Is(err, ErrNoKey) {
		t.Errorf("empty: %v", err)
	}
	for _, bad := range []string{"not a key", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := ParsePublicKey(bad); !errors.Is(err, ErrBadKey) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestStatus(t *testing.T) {
	for in, want := range map[string]string{
		"queued": "queued", "sending": "queued", "sent": "sent", "delivery_unconfirmed": "sent",
		"delivered": "delivered", "sending_failed": "failed", "delivery_failed": "undelivered", "": "queued",
	} {
		if got := Status(in); got != want {
			t.Errorf("Status(%q) = %q, want %q", in, got, want)
		}
	}
}

func apiErr(code, title, detail string) APIError {
	raw, _ := json.Marshal(code)
	return APIError{Code: raw, Title: title, Detail: detail}
}

func TestPlainErrorTenDLC(t *testing.T) {
	e := apiErr("40010", "Not 10DLC registered", "The from number isn't on an approved campaign. See https://telnyx.example/docs/10dlc?token=abc")
	if !TenDLC(e) || TooLarge(e) {
		t.Fatal("40010 is a 10DLC refusal")
	}
	got := PlainError(e)
	if !strings.HasPrefix(got, "Telnyx hasn't approved texting for this number yet.") || !strings.Contains(got, "Telnyx said: Not 10DLC registered.") {
		t.Fatalf("plain words: %q", got)
	}
	if strings.Contains(got, "http") || strings.Contains(got, "token=abc") || !strings.Contains(got, "[link]") {
		t.Fatalf("a web address passed through: %q", got)
	}
	numeric := APIError{Code: json.RawMessage(`40010`)}
	if !TenDLC(numeric) || numeric.CodeString() != "40010" {
		t.Fatal("a numeric code is read")
	}
	big := apiErr("40302", "Message too large", "")
	if !TooLarge(big) || !strings.Contains(PlainError(big), MediaLimitText) {
		t.Fatalf("too large: %q", PlainError(big))
	}
	if got := PlainError(apiErr("40305", "Invalid from", "")); got != "Telnyx couldn't send this text. Telnyx said: Invalid from." {
		t.Fatalf("other: %q", got)
	}
	for _, text := range []string{PlainError(e), PlainError(big)} {
		if strings.Contains(text, "—") || strings.Contains(text, "--") || strings.Contains(text, "!") {
			t.Errorf("style: %q", text)
		}
	}
}

func TestStripMediaURLs(t *testing.T) {
	raw := []byte(`{"data":{"event_type":"message.finalized","id":"e1","payload":{"id":"m1","cost":{"amount":"0.0040","currency":"USD"},` +
		`"media":[{"url":"https://core.example/share/abc?sig=1","content_type":"image/png"},{"content_type":"image/gif"}],` +
		`"errors":[{"code":"40300","title":"Media fetch failed","detail":"Couldn't fetch https://core.example/share/abc?sig=1"}]}},` +
		`"meta":{"attempt":1,"delivered_to":"https://firm.example/hooks/texting-telnyx/telnyx"}}`)
	out, links, err := StripMediaURLs(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0] != "https://core.example/share/abc?sig=1" || links[1] != "" {
		t.Fatalf("links: %q", links)
	}
	if strings.Contains(string(out), "share/abc") || strings.Contains(string(out), "firm.example") {
		t.Fatalf("a link was kept: %s", out)
	}
	if !strings.Contains(string(out), `"amount":"0.0040"`) || !strings.Contains(string(out), `"attempt":1`) {
		t.Fatalf("other fields changed: %s", out)
	}
	env, err := ParseEnvelope(out)
	if err != nil || env.Data.ID != "e1" {
		t.Fatalf("envelope: %v", err)
	}
	msg, err := ParseMessage(env.Data.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if amount, currency := msg.CostAmount(); amount != "0.0040" || currency != "USD" {
		t.Fatalf("cost %q %q", amount, currency)
	}
	if _, _, err := StripMediaURLs([]byte("not json")); err == nil {
		t.Fatal("not JSON was read")
	}
}
