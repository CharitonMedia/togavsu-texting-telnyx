package textingtelnyx

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/google/uuid"
)

type contractEnvelope struct {
	RequestID string          `json:"request_id"`
	Input     json.RawMessage `json:"input"`
	// Sender is the verified consumer module id, never read from the body.
	Sender string `json:"-"`
}

// Headers the core's broker sets on every forwarded contract call.
const (
	contractHeader          = "X-Togavsu-Contract"
	contractOperationHeader = "X-Togavsu-Contract-Operation"
	contractConsumerHeader  = "X-Togavsu-Contract-Consumer"
)

// readContract checks a forwarded call before reading anything, as the broker rules
// in docs/contracts/README.md require: both signatures, the sender bound to the
// consumer header, never the core as sender, and the contract and operation headers
// matching the path served. A call that fails gets HTTP 401 and no effect.
func (s *Server) readContract(w http.ResponseWriter, r *http.Request, operation string) (contractEnvelope, bool) {
	raw, err := readBounded(r.Body, int64(maxBodyBytes))
	if err != nil {
		writeJSON(w, httpOK, contractErr("invalid_input", "The request is too big to read."))
		return contractEnvelope{}, false
	}
	sender, err := modulekit.VerifyWebhookSender(s.c.WebhookSecret, r.Header, raw, s.now(), webhookSkew)
	if err != nil || sender == "" || sender == "core" || sender != r.Header.Get(contractConsumerHeader) ||
		r.Header.Get(contractHeader) != smsContract || r.Header.Get(contractOperationHeader) != operation {
		writeJSON(w, httpUnauthorized, map[string]string{"code": "bad_signature", "message": "the contract call does not verify"})
		return contractEnvelope{}, false
	}
	var env contractEnvelope
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil || dec.More() {
		writeJSON(w, httpOK, contractErr("invalid_input", "The request must be exactly request_id and input."))
		return contractEnvelope{}, false
	}
	if _, err := uuid.Parse(env.RequestID); err != nil {
		writeJSON(w, httpOK, contractErr("invalid_input", "request_id must be a UUID."))
		return contractEnvelope{}, false
	}
	if len(env.Input) == zero || env.Input[zero] != '{' {
		writeJSON(w, httpOK, contractErr("invalid_input", "input must be an object."))
		return contractEnvelope{}, false
	}
	env.Sender = sender
	return env, true
}

func contractOK(result any) map[string]any {
	return map[string]any{"ok": true, "result": result}
}

func contractErr(code, message string) map[string]any {
	return map[string]any{"ok": false, "error": map[string]string{"code": code, "message": message}}
}

// contractMessage is the plain-words message of a contract answer, or "".
func contractMessage(out map[string]any) string {
	e, _ := out["error"].(map[string]string)
	return e["message"]
}

// operationError carries a contract code and a staff-safe message.
type operationError struct{ Code, Message string }

func (e *operationError) Error() string { return e.Message }

type inputErr struct{ msg string }

func (e *inputErr) Error() string { return e.msg }

func errInput(msg string) error { return &inputErr{msg: msg} }

// contractResult turns an error into the contract's plain-words answer. Telnyx's own
// words pass through scrubbed of every web address.
func (s *Server) contractResult(result any, err error) map[string]any {
	if err == nil {
		return contractOK(result)
	}
	var ie *inputErr
	var oe *operationError
	var te *telnyxAPIError
	switch {
	case errors.As(err, &ie):
		return contractErr("invalid_input", ie.Error())
	case errors.As(err, &oe):
		return contractErr(oe.Code, oe.Message)
	case errors.As(err, &te) && (te.Status == httpUnauthorized || te.Status == httpForbidden):
		return contractErr("unavailable", "Telnyx refused the API key. An admin checks the key in Admin, Modules, Telnyx texting, Settings.")
	case errors.As(err, &te) && te.Status == httpNotFound:
		return contractErr("unavailable", "Telnyx can't find the messaging profile. An admin checks the messaging profile id in Admin, Modules, Telnyx texting, Settings.")
	case errors.As(err, &te) && te.Status == httpTooMany:
		return contractErr("unavailable", "Telnyx is limiting how fast texts go out. Try again in a minute.")
	case errors.As(err, &te) && te.Status >= httpBadRequest && te.Status < httpServerErr:
		first := te.first()
		if telnyx.TooLarge(first) {
			return contractErr("too_large", telnyx.PlainError(first))
		}
		return contractErr("invalid_input", telnyx.PlainError(first))
	default:
		s.c.Log.Printf("texting-telnyx: operation failed: %v", err)
		return contractErr("unavailable", "Telnyx can't be reached right now. Try again in a minute.")
	}
}

// numbers lists the messaging profile's numbers. It has no side effect.
func (s *Server) contractNumbers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.readContract(w, r, "numbers"); !ok {
		return
	}
	numbers, err := s.ListNumbers(r.Context())
	if numbers == nil {
		numbers = []Number{}
	}
	writeJSON(w, httpOK, s.contractResult(map[string]any{"numbers": numbers}, err))
}

var e164Pattern = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

// send posts one message. Its receipt is kept by request_id so a repeat returns the
// first answer and never sends twice.
func (s *Server) contractSend(w http.ResponseWriter, r *http.Request) {
	env, ok := s.readContract(w, r, "send")
	if !ok {
		return
	}
	writeJSON(w, httpOK, s.withIdempotency(r.Context(), "sms/send", env, func() (any, error) {
		var in struct {
			ProviderNumberID string   `json:"provider_number_id"`
			ToE164           string   `json:"to_e164"`
			Body             string   `json:"body"`
			Media            []string `json:"media"`
		}
		if err := json.Unmarshal(env.Input, &in); err != nil {
			return nil, errInput("The send request isn't readable.")
		}
		if strings.TrimSpace(in.ProviderNumberID) == "" {
			return nil, errInput("provider_number_id is required.")
		}
		if !e164Pattern.MatchString(in.ToE164) {
			return nil, errInput("to_e164 must be a phone number in E.164 form, like +15555550100.")
		}
		if strings.TrimSpace(in.Body) == "" && len(in.Media) == zero {
			return nil, errInput("A text needs words or a picture.")
		}
		for _, link := range in.Media {
			if u, err := url.Parse(link); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, errInput("Each media entry must be a file share link.")
			}
		}
		sent, err := s.SendMessage(r.Context(), in.ProviderNumberID, in.ToE164, in.Body, in.Media)
		if err != nil {
			return nil, err
		}
		return map[string]any{"provider_message_id": sent.MessageID, "status": sent.Status}, nil
	}))
}

// withIdempotency claims the verified sender and request_id in a transaction before the side effect runs;
// concurrent repeats wait for its result rather than sending again. A failed send
// keeps no receipt, so the consumer may try again.
func (s *Server) withIdempotency(ctx context.Context, operation string, env contractEnvelope, run func() (any, error)) map[string]any {
	if s.c.DB == nil {
		return contractErr("unavailable", "The module's database is unavailable.")
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return s.contractResult(nil, err)
	}
	defer tx.Rollback()
	claim, err := tx.ExecContext(ctx, `INSERT INTO contract_request_ids(sender,request_id,operation,result,created_at) VALUES($1,$2,$3,NULL,$4) ON CONFLICT(sender,request_id) DO NOTHING`, env.Sender, env.RequestID, operation, s.now())
	if err != nil {
		return s.contractResult(nil, err)
	}
	n, err := claim.RowsAffected()
	if err != nil {
		return s.contractResult(nil, err)
	}
	if n == int64(zero) {
		var stored []byte
		var previous string
		if err := tx.QueryRowContext(ctx, `SELECT operation,result FROM contract_request_ids WHERE sender=$1 AND request_id=$2`, env.Sender, env.RequestID).Scan(&previous, &stored); err != nil {
			return s.contractResult(nil, err)
		}
		if previous != operation {
			return contractErr("invalid_input", "request_id was used for another operation.")
		}
		var out map[string]any
		if err := json.Unmarshal(stored, &out); err != nil {
			return s.contractResult(nil, err)
		}
		return out
	}
	result, err := run()
	out := s.contractResult(result, err)
	if err != nil {
		return out
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return s.contractResult(nil, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contract_request_ids SET result=$3::jsonb WHERE sender=$1 AND request_id=$2`, env.Sender, env.RequestID, string(raw)); err != nil {
		return s.contractResult(nil, err)
	}
	if err := tx.Commit(); err != nil {
		return s.contractResult(nil, err)
	}
	return out
}

// media serves a staged inbound file. Telnyx's own link has usually expired by now.
func (s *Server) contractMedia(w http.ResponseWriter, r *http.Request) {
	env, ok := s.readContract(w, r, "media")
	if !ok {
		return
	}
	var in struct {
		MediaRef string `json:"media_ref"`
	}
	if err := json.Unmarshal(env.Input, &in); err != nil || strings.TrimSpace(in.MediaRef) == "" {
		writeJSON(w, httpOK, contractErr("invalid_input", "media_ref is required."))
		return
	}
	writeJSON(w, httpOK, s.contractResult(s.stagedMedia(r.Context(), in.MediaRef)))
}

func (s *Server) stagedMedia(ctx context.Context, ref string) (any, error) {
	if s.c.DB == nil {
		return nil, errors.New("module database unavailable")
	}
	var state, ct string
	var body []byte
	err := s.c.DB.QueryRowContext(ctx, `SELECT state,content_type,bytes FROM staged_media WHERE ref=$1`, ref).Scan(&state, &ct, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &operationError{Code: "not_found", Message: "There's no picture or file with that reference."}
	}
	if err != nil {
		return nil, err
	}
	switch state {
	case mediaPending:
		return nil, &operationError{Code: "unavailable", Message: "The picture hasn't been copied from Telnyx yet. Try again in a minute."}
	case mediaTooLarge:
		return nil, &operationError{Code: "too_large", Message: "The picture or file is bigger than the core's contract size limit."}
	case mediaHeld:
		if body == nil {
			break
		}
		limit, err := s.mediaByteLimit(ctx, ct)
		if err != nil {
			return nil, err
		}
		if int64(len(body)) > limit {
			return nil, &operationError{Code: "too_large", Message: "The picture or file is bigger than the core's contract size limit."}
		}
		return map[string]any{"content_type": ct, "bytes_base64": base64.StdEncoding.EncodeToString(body)}, nil
	}
	return nil, &operationError{Code: "expired", Message: "Telnyx texting no longer holds this picture or file."}
}

// retention is how long webhooks and picture copies are kept.
func retention(settings map[string]string) (time.Duration, error) {
	days, err := settingInt(settings, "retention_days")
	if err != nil {
		return time.Duration(zero), err
	}
	return time.Duration(days) * hoursPerDay, nil
}
