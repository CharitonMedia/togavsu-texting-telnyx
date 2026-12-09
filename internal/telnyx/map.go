package telnyx

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Envelope is a Telnyx API v2 webhook: {"data": {...}, "meta": {...}}.
type Envelope struct {
	Data struct {
		RecordType string          `json:"record_type"`
		EventType  string          `json:"event_type"`
		ID         string          `json:"id"`
		OccurredAt string          `json:"occurred_at"`
		Payload    json.RawMessage `json:"payload"`
	} `json:"data"`
}

// ParseEnvelope reads a webhook body. It needs the event id and type.
func ParseEnvelope(raw []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, errors.New("the webhook isn't JSON")
	}
	if strings.TrimSpace(env.Data.ID) == "" || strings.TrimSpace(env.Data.EventType) == "" {
		return Envelope{}, errors.New("the webhook has no event id or event type")
	}
	return env, nil
}

// Address is one end of a message.
type Address struct {
	PhoneNumber string `json:"phone_number"`
	Status      string `json:"status"`
}

// Media is one picture or file on a message.
type Media struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"`
}

// Cost is what Telnyx charged, as it reports it.
type Cost struct {
	Amount   json.RawMessage `json:"amount"`
	Currency string          `json:"currency"`
}

// APIError is one entry of Telnyx's errors array, on an API answer or a message.
type APIError struct {
	Code   json.RawMessage `json:"code"`
	Title  string          `json:"title"`
	Detail string          `json:"detail"`
}

// CodeString is the error code as text; Telnyx sends it as a string or a number.
func (e APIError) CodeString() string { return rawText(e.Code) }

// Message is the message object Telnyx puts in a webhook payload and in the answer
// to POST /v2/messages.
type Message struct {
	ID                 string     `json:"id"`
	Direction          string     `json:"direction"`
	MessagingProfileID string     `json:"messaging_profile_id"`
	From               Address    `json:"from"`
	To                 []Address  `json:"to"`
	Text               string     `json:"text"`
	Media              []Media    `json:"media"`
	ReceivedAt         string     `json:"received_at"`
	SentAt             string     `json:"sent_at"`
	CompletedAt        string     `json:"completed_at"`
	Cost               *Cost      `json:"cost"`
	Errors             []APIError `json:"errors"`
}

// ParseMessage reads a message payload.
func ParseMessage(raw json.RawMessage) (Message, error) {
	var m Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return Message{}, errors.New("the webhook payload isn't a message")
	}
	return m, nil
}

// FirstTo is the message's first recipient. Texting sends to one number at a time.
func (m Message) FirstTo() Address {
	if len(m.To) == zero {
		return Address{}
	}
	return m.To[zero]
}

// CostAmount is the cost as a decimal string, or "" when Telnyx gave none.
func (m Message) CostAmount() (amount, currency string) {
	if m.Cost == nil {
		return "", ""
	}
	amount = rawText(m.Cost.Amount)
	if amount == "" {
		return "", ""
	}
	return amount, strings.ToUpper(strings.TrimSpace(m.Cost.Currency))
}

// rawText reads a JSON string or number as text; null and other values are "".
func rawText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == zero || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return n.String()
	}
	return ""
}

// Status turns a Telnyx recipient status into sms.provider.v1's status. Telnyx's
// statuses are queued, sending, sent, delivered, sending_failed, delivery_failed and
// delivery_unconfirmed.
func Status(telnyxStatus string) string {
	switch strings.ToLower(strings.TrimSpace(telnyxStatus)) {
	case "sent", "delivery_unconfirmed":
		return "sent"
	case "delivered":
		return "delivered"
	case "sending_failed", "failed":
		return "failed"
	case "delivery_failed":
		return "undelivered"
	default:
		return "queued"
	}
}

// Error codes from Telnyx's messaging error list that the module treats specially.
var (
	// tenDLCCodes: the sending number isn't registered to a 10DLC campaign.
	tenDLCCodes = map[string]bool{"40010": true}
	// tooLargeCodes: the message or its media is over Telnyx's size limit.
	tooLargeCodes = map[string]bool{"40302": true}
)

// MediaLimitText is Telnyx's published limit on a text's media, in plain words.
const MediaLimitText = "Telnyx takes pictures and files up to 1 MB in all on one text."

// TenDLC reports whether a Telnyx error is a business texting (10DLC) refusal.
func TenDLC(e APIError) bool {
	if tenDLCCodes[e.CodeString()] {
		return true
	}
	return strings.Contains(strings.ToUpper(e.Title+" "+e.Detail), "10DLC")
}

// TooLarge reports whether a Telnyx error says the media is too big.
func TooLarge(e APIError) bool {
	if tooLargeCodes[e.CodeString()] {
		return true
	}
	words := strings.ToLower(e.Title + " " + e.Detail)
	return strings.Contains(words, "too large") || strings.Contains(words, "exceeds") && strings.Contains(words, "size")
}

var urlPattern = regexp.MustCompile(`(?i)\b(?:https?|ftp)://\S+`)

// Scrub takes every web address out of Telnyx's words, so a share link Telnyx
// repeats in an error never reaches a log, event or response.
func Scrub(text string) string {
	return strings.TrimSpace(urlPattern.ReplaceAllString(text, "[link]"))
}

// TelnyxSaid is Telnyx's own words for an error, scrubbed, or "".
func TelnyxSaid(e APIError) string {
	words := Scrub(e.Title)
	if detail := Scrub(e.Detail); detail != "" && !strings.EqualFold(detail, words) {
		if words != "" {
			words += ". "
		}
		words += detail
	}
	return strings.TrimSuffix(strings.TrimSpace(words), ".")
}

// PlainError is the staff-facing sentence for a Telnyx refusal. A 10DLC refusal
// says what to do, then passes Telnyx's own words through.
func PlainError(e APIError) string {
	said := TelnyxSaid(e)
	var out string
	switch {
	case TenDLC(e):
		out = "Telnyx hasn't approved texting for this number yet. Finish its 10DLC business texting registration in Telnyx, then send the text again."
	case TooLarge(e):
		out = "Telnyx refused the text because its pictures or files are too big. " + MediaLimitText
	default:
		out = "Telnyx couldn't send this text."
	}
	if said != "" {
		out += " Telnyx said: " + said + "."
	}
	return out
}

// FirstError is the first entry of an errors array, if any.
func FirstError(errs []APIError) (APIError, bool) {
	if len(errs) == zero {
		return APIError{}, false
	}
	return errs[zero], true
}

// StripMediaURLs removes every media url from a webhook body's data.payload.media,
// and every web address from its errors' words, and returns the media links it took
// out, in order. Outbound webhooks repeat the core
// share links the module sent, which no table may hold; inbound links are staged
// on their own row and fetched once.
func StripMediaURLs(raw []byte) ([]byte, []string, error) {
	var body map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return nil, nil, errors.New("the webhook isn't JSON")
	}
	var links []string
	data, _ := body["data"].(map[string]any)
	payload, _ := data["payload"].(map[string]any)
	if media, ok := payload["media"].([]any); ok {
		for _, item := range media {
			m, _ := item.(map[string]any)
			if m == nil {
				links = append(links, "")
				continue
			}
			link, _ := m["url"].(string)
			links = append(links, link)
			delete(m, "url")
		}
	}
	// Telnyx can repeat a share link in an error's words; keep the words, not the link.
	if errs, ok := payload["errors"].([]any); ok {
		for _, item := range errs {
			if e, _ := item.(map[string]any); e != nil {
				for _, k := range []string{"title", "detail"} {
					if text, ok := e[k].(string); ok {
						e[k] = Scrub(text)
					}
				}
			}
		}
	}
	if meta, ok := body["meta"].(map[string]any); ok {
		delete(meta, "delivered_to")
	}
	out, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	return out, links, nil
}

// StatusTime is Telnyx's own time for the status a message.sent or
// message.finalized webhook reports, as Telnyx gave it: sent_at for message.sent,
// completed_at for message.finalized, then the other of the two, then the event's
// occurred_at. It is "" when the webhook gives none.
func StatusTime(eventType, occurredAt string, m Message) string {
	first, second := m.CompletedAt, m.SentAt
	if eventType == EventSent {
		first, second = m.SentAt, m.CompletedAt
	}
	for _, at := range []string{first, second, occurredAt} {
		if at = strings.TrimSpace(at); at != "" {
			return at
		}
	}
	return ""
}

// RepeatsLinks reports whether a message.sent or message.finalized webhook, or
// Telnyx's answer to a send, carries a media url or a web address in an error's
// words. On outbound messages those are the core's file share links, which no
// event, response or table may repeat, so such bytes can't go out whole.
func RepeatsLinks(raw []byte) bool {
	var body struct {
		Data struct {
			Payload *Message `json:"payload"`
			Message
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return true
	}
	msg := body.Data.Message
	if body.Data.Payload != nil {
		msg = *body.Data.Payload
	}
	for _, m := range msg.Media {
		if strings.TrimSpace(m.URL) != "" {
			return true
		}
	}
	for _, e := range msg.Errors {
		if urlPattern.MatchString(e.Title) || urlPattern.MatchString(e.Detail) {
			return true
		}
	}
	return false
}
