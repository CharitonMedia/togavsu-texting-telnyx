package textingtelnyx

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
)

// carrierRecord is sms.provider.v1's carrier record: what Telnyx sent, kept as
// evidence of where a text came from and when. PayloadBase64 is the body with every
// media address, share link and signed URL replaced by [removed] and every other
// byte as received; PayloadSHA256 is the hash of the original bytes and Redacted
// lists the paths of the values replaced.
type carrierRecord struct {
	Source            string            `json:"source"`
	ReceivedAt        string            `json:"received_at"`
	Headers           map[string]string `json:"headers"`
	PayloadBase64     string            `json:"payload_base64"`
	PayloadSHA256     string            `json:"payload_sha256"`
	Redacted          []string          `json:"redacted"`
	SignatureVerified bool              `json:"signature_verified"`
}

// Carrier record sources.
const (
	sourceWebhook     = "webhook"
	sourceAPIResponse = "api_response"
)

// carrierRecordMaxBytes is the contract's limit on a carrier record's body, 256 KiB.
var carrierRecordMaxBytes = one << (twenty - two)

// telnyxRequestIDHeader is the request id header Telnyx puts on its API answers.
const telnyxRequestIDHeader = "x-request-id"

// The only headers a carrier record keeps, by source: the ones Telnyx signs and
// times a webhook with, plus content-type, date and Telnyx's request id. Every
// other header, an authorization header or cookie above all, is left out.
var (
	webhookRecordHeaders     = []string{telnyx.SignatureHeader, telnyx.TimestampHeader, "content-type", "date", telnyxRequestIDHeader}
	apiResponseRecordHeaders = []string{"content-type", "date", telnyxRequestIDHeader}
)

// newCarrierRecord builds a record from the exact bytes received at at, keeping
// only the named headers. verified is the signature check already made on raw, the
// original bytes. shareLinks are the CORE-44 links the module was given for a send,
// if any. Before the record is made, telnyx.RedactMedia replaces every media
// address, share link and signed URL in the bytes with [removed]. It returns nil,
// and logs why without the body, when the body is over carrierRecordMaxBytes or
// can't be read as JSON, since then its media addresses can't be found.
func (s *Server) newCarrierRecord(source, what string, at time.Time, h http.Header, keep []string, raw []byte, verified bool, shareLinks []string) *carrierRecord {
	if len(raw) > carrierRecordMaxBytes {
		s.c.Log.Printf("texting-telnyx: carrier record left out: the %s body is %d bytes, over the 256 KiB limit", what, len(raw))
		return nil
	}
	sum := sha256.Sum256(raw)
	redactedBody, paths, err := telnyx.RedactMedia(raw, shareLinks)
	if err != nil {
		s.c.Log.Printf("texting-telnyx: carrier record left out: the %s body can't be read for its media addresses: %v", what, err)
		return nil
	}
	headers := map[string]string{}
	for _, name := range keep {
		if values := h.Values(name); len(values) > zero {
			headers[strings.ToLower(name)] = strings.Join(values, ", ")
		}
	}
	return &carrierRecord{
		Source:            source,
		ReceivedAt:        at.UTC().Format(time.RFC3339Nano),
		Headers:           headers,
		PayloadBase64:     base64.StdEncoding.EncodeToString(redactedBody),
		PayloadSHA256:     hex.EncodeToString(sum[:]),
		Redacted:          paths,
		SignatureVerified: verified,
	}
}

// carrierRecordJSON is a record as stored until its event goes out, or nil.
func carrierRecordJSON(rec *carrierRecord) ([]byte, error) {
	if rec == nil {
		return nil, nil
	}
	return json.Marshal(rec)
}
