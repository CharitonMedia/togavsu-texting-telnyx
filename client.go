package textingtelnyx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
)

// settingsSnapshotKey keeps a worker pass's settings for every call in that pass;
// other requests read current settings from the core.
type settingsSnapshotKey struct{}

func (s *Server) loadSettingsMap(ctx context.Context) (map[string]string, error) {
	if settings, ok := ctx.Value(settingsSnapshotKey{}).(map[string]string); ok {
		return settings, nil
	}
	var rows []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/v1/modules/"+ID+"/settings", "", nil, &rows); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

// errNotSetUp is answered when the API key or messaging profile id is missing.
var errNotSetUp = &operationError{Code: "unavailable", Message: "Telnyx texting isn't set up yet. An admin enters the Telnyx API key and messaging profile id in Admin, Modules, Telnyx texting, Settings."}

type telnyxCreds struct {
	APIKey    string
	ProfileID string
}

func (s *Server) creds(ctx context.Context) (telnyxCreds, error) {
	m, err := s.loadSettingsMap(ctx)
	if err != nil {
		return telnyxCreds{}, err
	}
	c := telnyxCreds{APIKey: strings.TrimSpace(m["telnyx_api_key"]), ProfileID: strings.TrimSpace(m["messaging_profile_id"])}
	if c.APIKey == "" || c.ProfileID == "" {
		return telnyxCreds{}, errNotSetUp
	}
	return c, nil
}

// telnyxAPIError is a non-2xx answer from the Telnyx API. Error keeps no body text,
// so logging it can't leak anything Telnyx echoed.
type telnyxAPIError struct {
	Status int
	Errors []telnyx.APIError
}

func (e *telnyxAPIError) Error() string { return fmt.Sprintf("Telnyx returned HTTP %d", e.Status) }

func (e *telnyxAPIError) first() telnyx.APIError {
	first, _ := telnyx.FirstError(e.Errors)
	return first
}

// telnyxAnswer is a Telnyx API answer as received: its headers, exact body bytes
// and the time it came back.
type telnyxAnswer struct {
	Header http.Header
	Raw    []byte
	At     time.Time
}

// telnyxJSON calls the Telnyx API once. Togavsu never sends a text again on its own.
func (s *Server) telnyxJSON(ctx context.Context, key, method, apiPath string, body, out any) error {
	_, err := s.telnyxCall(ctx, key, method, apiPath, body, out)
	return err
}

// telnyxCall is telnyxJSON that also returns a successful answer as received.
func (s *Server) telnyxCall(ctx context.Context, key, method, apiPath string, body, out any) (telnyxAnswer, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return telnyxAnswer{}, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.c.TelnyxAPIBase, "/")+apiPath, rd)
	if err != nil {
		return telnyxAnswer{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		return telnyxAnswer{}, &unreachableError{mayHaveArrived: !neverConnected(err)}
	}
	defer resp.Body.Close()
	raw, err := readBounded(resp.Body, int64(maxBodyBytes))
	if err != nil {
		return telnyxAnswer{}, &unreachableError{mayHaveArrived: true}
	}
	answer := telnyxAnswer{Header: resp.Header, Raw: raw, At: s.now()}
	if resp.StatusCode < httpOK || resp.StatusCode >= httpMultiple {
		var problem struct {
			Errors []telnyx.APIError `json:"errors"`
		}
		_ = json.Unmarshal(raw, &problem)
		return telnyxAnswer{}, &telnyxAPIError{Status: resp.StatusCode, Errors: problem.Errors}
	}
	if out == nil {
		return answer, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return telnyxAnswer{}, errors.New("Telnyx sent an answer the module can't read")
	}
	return answer, nil
}

// errTelnyxUnreachable hides the transport error, which can name the request URL.
var errTelnyxUnreachable = errors.New("Telnyx can't be reached")

// unreachableError is a Telnyx call whose answer never came back. mayHaveArrived
// is false only when the connection was never made, so Telnyx can't have the request.
type unreachableError struct{ mayHaveArrived bool }

func (e *unreachableError) Error() string { return errTelnyxUnreachable.Error() }

func (e *unreachableError) Is(target error) bool { return target == errTelnyxUnreachable }

// neverConnected reports a transport error from before any byte of the request
// left: a failed dial or a proxy that refused the tunnel.
func neverConnected(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect") {
		return true
	}
	var dns *net.DNSError
	return errors.As(err, &dns)
}

// errSendOutcomeUnknown is a send that may have reached Telnyx without its answer
// coming back. The send's receipt keeps it, so a repeat never sends the text again.
var errSendOutcomeUnknown = errors.New("Telnyx's answer to a send never came back")

// Number is one number on the messaging profile.
type Number struct {
	ProviderNumberID string  `json:"provider_number_id"`
	E164             string  `json:"e164"`
	Label            string  `json:"label"`
	ProviderUserID   *string `json:"provider_user_id"`
}

// ListNumbers reads every page of the messaging profile's phone numbers and keeps a
// copy of each number's id so inbound texts can name it.
func (s *Server) ListNumbers(ctx context.Context) ([]Number, error) {
	c, err := s.creds(ctx)
	if err != nil {
		return nil, err
	}
	var out []Number
	for page := one; ; page++ {
		q := url.Values{"page[number]": {strconv.Itoa(page)}, "page[size]": {strconv.Itoa(numbersPageSize)}}
		var resp struct {
			Data []struct {
				ID          string `json:"id"`
				PhoneNumber string `json:"phone_number"`
				Type        string `json:"type"`
			} `json:"data"`
			Meta struct {
				TotalPages int `json:"total_pages"`
			} `json:"meta"`
		}
		if err := s.telnyxJSON(ctx, c.APIKey, http.MethodGet, "/v2/messaging_profiles/"+url.PathEscape(c.ProfileID)+"/phone_numbers?"+q.Encode(), nil, &resp); err != nil {
			return nil, err
		}
		for _, n := range resp.Data {
			if n.ID == "" || n.PhoneNumber == "" {
				continue
			}
			out = append(out, Number{ProviderNumberID: n.ID, E164: n.PhoneNumber, Label: numberLabel(n.PhoneNumber, n.Type)})
		}
		if page >= resp.Meta.TotalPages || len(resp.Data) == zero {
			break
		}
	}
	s.rememberNumbers(ctx, out)
	return out, nil
}

func numberLabel(e164, kind string) string {
	switch kind {
	case "tollfree", "toll_free":
		return e164 + " (toll-free)"
	case "shortcode", "short_code":
		return e164 + " (short code)"
	default:
		return e164
	}
}

// rememberNumbers caches the profile's numbers; a failure only costs a lookup later.
func (s *Server) rememberNumbers(ctx context.Context, numbers []Number) {
	if s.c.DB == nil {
		return
	}
	for _, n := range numbers {
		if _, err := s.c.DB.ExecContext(ctx, `INSERT INTO profile_numbers(provider_number_id,e164,seen_at) VALUES($1,$2,$3)
 ON CONFLICT(provider_number_id) DO UPDATE SET e164=EXCLUDED.e164, seen_at=EXCLUDED.seen_at`, n.ProviderNumberID, n.E164, s.now()); err != nil {
			s.c.Log.Printf("texting-telnyx: number cache: %v", err)
			return
		}
	}
}

// numberID finds the Telnyx number id for a firm number, from the cache or Telnyx.
// A number not on the profile keeps its E.164 form as its id.
func (s *Server) numberID(ctx context.Context, e164 string) (string, error) {
	if id := s.cachedNumberID(ctx, e164); id != "" {
		return id, nil
	}
	numbers, err := s.ListNumbers(ctx)
	if err != nil {
		return "", err
	}
	for _, n := range numbers {
		if n.E164 == e164 {
			return n.ProviderNumberID, nil
		}
	}
	return e164, nil
}

func (s *Server) cachedNumberID(ctx context.Context, e164 string) string {
	if s.c.DB == nil {
		return ""
	}
	var id string
	if err := s.c.DB.QueryRowContext(ctx, `SELECT provider_number_id FROM profile_numbers WHERE e164=$1 ORDER BY seen_at DESC LIMIT 1`, e164).Scan(&id); err != nil {
		return ""
	}
	return id
}

// fromNumber finds the E.164 number for a Telnyx number id: from the
// profile_numbers cache first, and from Telnyx only when the cache doesn't have it.
// "" means the number isn't on the messaging profile.
func (s *Server) fromNumber(ctx context.Context, numberID string) (string, error) {
	if s.c.DB != nil {
		var e164 string
		if err := s.c.DB.QueryRowContext(ctx, `SELECT e164 FROM profile_numbers WHERE provider_number_id=$1`, numberID).Scan(&e164); err == nil && e164 != "" {
			return e164, nil
		}
	}
	numbers, err := s.ListNumbers(ctx)
	if err != nil {
		return "", err
	}
	for _, n := range numbers {
		if n.ProviderNumberID == numberID {
			return n.E164, nil
		}
	}
	return "", nil
}

// SendResult is what POST /v2/messages answered. Record is Telnyx's answer as
// received, or nil.
type SendResult struct {
	MessageID string
	Status    string
	Record    *carrierRecord
}

// SendMessage posts one message on the messaging profile from the number with id
// numberID. media holds the core share links; Telnyx fetches them itself.
func (s *Server) SendMessage(ctx context.Context, numberID, to, text string, media []string) (SendResult, error) {
	c, err := s.creds(ctx)
	if err != nil {
		return SendResult{}, err
	}
	from, err := s.fromNumber(ctx, numberID)
	if err != nil {
		return SendResult{}, err
	}
	if from == "" {
		return SendResult{}, errInput("That number isn't on the Telnyx messaging profile. Pick a number from the numbers list.")
	}
	body := map[string]any{"from": from, "to": to, "text": text, "messaging_profile_id": c.ProfileID}
	if len(media) > zero {
		body["media_urls"] = media
	}
	var resp struct {
		Data telnyx.Message `json:"data"`
	}
	answer, err := s.telnyxCall(ctx, c.APIKey, http.MethodPost, "/v2/messages", body, &resp)
	if err != nil {
		var te *telnyxAPIError
		var ue *unreachableError
		switch {
		case errors.As(err, &te) && te.Status >= httpBadRequest && te.Status < httpServerErr:
			return SendResult{}, err // Telnyx refused the text; nothing was sent.
		case errors.As(err, &ue) && !ue.mayHaveArrived:
			return SendResult{}, err // The request never left.
		default:
			s.c.Log.Printf("texting-telnyx: send outcome unknown: %v", err)
			return SendResult{}, errSendOutcomeUnknown
		}
	}
	if resp.Data.ID == "" {
		s.c.Log.Printf("texting-telnyx: send outcome unknown: Telnyx answered without a message id")
		return SendResult{}, errSendOutcomeUnknown
	}
	return SendResult{MessageID: resp.Data.ID, Status: telnyx.Status(resp.Data.FirstTo().Status), Record: s.sendRecord(answer, len(media) > zero)}, nil
}

// sendRecord is the carrier record of Telnyx's answer to a send. Telnyx repeats a
// text's media urls in its answer, and those are the core's file share links, which
// no response may repeat: a text with media gets none, and the log says so without
// the body.
func (s *Server) sendRecord(answer telnyxAnswer, hadMedia bool) *carrierRecord {
	if hadMedia || telnyx.RepeatsLinks(answer.Raw) {
		s.c.Log.Printf("texting-telnyx: carrier record left out: Telnyx's answer to the send repeats a file share link")
		return nil
	}
	return s.newCarrierRecord(sourceAPIResponse, "send answer", answer.At, answer.Header, apiResponseRecordHeaders, answer.Raw, false)
}

// readBounded always checks the extra byte; overflow never returns partial data.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	if limit < int64(zero) {
		return nil, fmt.Errorf("invalid response limit")
	}
	b, err := io.ReadAll(io.LimitReader(r, limit+int64(one)))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	return b, nil
}

var errTooLarge = &operationError{Code: "too_large", Message: "The file is over the core's contract size limit."}

// contractCallMaxBytes reads the current core limit with the module service principal.
func (s *Server) contractCallMaxBytes(ctx context.Context) (int64, error) {
	var setting struct {
		Value json.RawMessage `json:"value"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/v1/settings/modules.contract_call_max_bytes", "", nil, &setting); err != nil {
		return int64(zero), err
	}
	text := strings.Trim(strings.TrimSpace(string(setting.Value)), `"`)
	limit, err := strconv.ParseInt(text, ten, float64Bits)
	if err != nil || limit < int64(one) {
		return int64(zero), fmt.Errorf("core returned an invalid contract byte limit")
	}
	return limit, nil
}

// mediaByteLimit is the largest file the media operation can return inside the
// core's contract limit, allowing for the JSON envelope and base64 growth.
func (s *Server) mediaByteLimit(ctx context.Context, ct string) (int64, error) {
	n, err := s.c.ContractCallMaxBytes(ctx)
	if err != nil {
		return int64(zero), err
	}
	empty, err := json.Marshal(contractOK(map[string]string{"content_type": ct, "bytes_base64": ""}))
	if err != nil {
		return int64(zero), err
	}
	available := n - int64(len(empty)) - int64(one) // JSON encoder's trailing newline.
	if available < int64(zero) {
		return int64(zero), nil
	}
	return (available / int64(base64OutputBlock)) * int64(base64InputBlock), nil
}

// mediaHostAllowed accepts only HTTPS links on port 443 of the manifest's network
// hosts: api.telnyx.com and media.telnyx.com, where Telnyx serves inbound MMS
// pictures. Every other host is refused, in tests too.
func (s *Server) mediaHostAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return false
	}
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range s.hosts {
		if host == h {
			return true
		}
	}
	return false
}

// fetchMedia downloads one inbound file from Telnyx's expiring link. The link is
// presigned, so no API key or other credential goes with it. Gone or refused links
// are expired.
func (s *Server) fetchMedia(ctx context.Context, link string, limit int64) (string, []byte, string, error) {
	if !s.mediaHostAllowed(link) {
		return "", nil, mediaExpired, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", nil, mediaExpired, nil
	}
	client := *s.c.HTTP
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !s.mediaHostAllowed(next.URL.String()) || len(via) >= ten {
			return errors.New("Telnyx redirected a picture to a host the module may not reach")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, "", errTelnyxUnreachable
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == httpForbidden || resp.StatusCode == httpNotFound || resp.StatusCode == httpGone:
		return "", nil, mediaExpired, nil
	case resp.StatusCode < httpOK || resp.StatusCode >= httpMultiple:
		return "", nil, "", &telnyxAPIError{Status: resp.StatusCode}
	}
	ct := resp.Header.Get("Content-Type")
	if i := strings.Index(ct, ";"); i >= zero {
		ct = strings.TrimSpace(ct[:i])
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	body, err := readBounded(resp.Body, limit)
	if errors.Is(err, errTooLarge) {
		return ct, nil, mediaTooLarge, nil
	}
	if err != nil {
		return "", nil, "", errTelnyxUnreachable
	}
	return ct, body, mediaHeld, nil
}
