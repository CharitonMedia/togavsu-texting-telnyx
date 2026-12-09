package telnyx

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Reasons a webhook is refused. They name the check, never a key or a body.
var (
	ErrNoKey         = errors.New("the Telnyx webhook public key isn't set")
	ErrBadKey        = errors.New("the Telnyx webhook public key can't be read")
	ErrNoSignature   = errors.New("the webhook has no telnyx-signature-ed25519 or telnyx-timestamp header")
	ErrBadTimestamp  = errors.New("the webhook's telnyx-timestamp isn't a time")
	ErrStale         = errors.New("the webhook's timestamp is more than 5 minutes off")
	ErrBadSignature  = errors.New("the webhook signature doesn't match the Telnyx public key")
	ErrUnreadableSig = errors.New("the webhook signature isn't base64")
)

// ParsePublicKey reads the webhook public key the Telnyx portal shows: base64 of
// the raw 32-byte Ed25519 key. A PEM or base64 DER public key is read too.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, ErrNoKey
	}
	if block, _ := pem.Decode([]byte(text)); block != nil {
		return parseDER(block.Bytes)
	}
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(text); err != nil {
			return nil, ErrBadKey
		}
	}
	if len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), nil
	}
	return parseDER(raw)
}

func parseDER(der []byte) (ed25519.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, ErrBadKey
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, ErrBadKey
	}
	return pub, nil
}

// Verify checks a Telnyx webhook: the Ed25519 signature in telnyx-signature-ed25519
// over "<telnyx-timestamp>|<raw body>", with a timestamp within WebhookWindow of now
// either way.
func Verify(pub ed25519.PublicKey, raw []byte, signature, timestamp string, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrNoKey
	}
	if err := CheckHeaders(signature, timestamp, now); err != nil {
		return err
	}
	signature, timestamp = strings.TrimSpace(signature), strings.TrimSpace(timestamp)
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return ErrUnreadableSig
	}
	msg := make([]byte, zero, len(timestamp)+one+len(raw))
	msg = append(msg, timestamp...)
	msg = append(msg, '|')
	msg = append(msg, raw...)
	if !ed25519.Verify(pub, msg, sig) {
		return ErrBadSignature
	}
	return nil
}

// CheckHeaders makes the checks that need no key: both headers are there and the
// timestamp is within WebhookWindow of now. Verify makes them too.
func CheckHeaders(signature, timestamp string, now time.Time) error {
	signature, timestamp = strings.TrimSpace(signature), strings.TrimSpace(timestamp)
	if signature == "" || timestamp == "" {
		return ErrNoSignature
	}
	secs, err := strconv.ParseInt(timestamp, ten, int64Bits)
	if err != nil {
		return ErrBadTimestamp
	}
	at := time.Unix(secs, int64(zero))
	if d := now.Sub(at); d > WebhookWindow || d < -WebhookWindow {
		return ErrStale
	}
	return nil
}

// Sign signs a webhook body the way Telnyx does. Only the local fake and tests use
// it; the module never holds a private key.
func Sign(priv ed25519.PrivateKey, raw []byte, timestamp string) string {
	msg := append([]byte(timestamp+"|"), raw...)
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
}
