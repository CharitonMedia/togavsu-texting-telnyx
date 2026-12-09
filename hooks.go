package textingtelnyx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/google/uuid"
)

// telnyxHook is POST /hooks/telnyx, which the core serves at /hooks/texting-telnyx/telnyx.
// It checks the Ed25519 signature and the timestamp before anything is kept: a
// refused webhook is stored nowhere. A verified one is stored in the inbox, with
// its inbound picture links on their own staging rows, then acknowledged, and the
// worker is woken to fetch the pictures before Telnyx's links expire.
func (s *Server) telnyxHook(w http.ResponseWriter, r *http.Request) {
	raw, err := readBounded(r.Body, int64(maxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"code": "too_large", "message": "The webhook is too big."})
		return
	}
	settings, err := s.loadSettingsMap(r.Context())
	if err != nil {
		s.c.Log.Printf("texting-telnyx: webhook settings: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "unavailable", "message": "The module can't read its settings right now."})
		return
	}
	pub, err := telnyx.ParsePublicKey(settings["webhook_public_key"])
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "not_set_up", "message": err.Error() + ". An admin enters it in Admin, Modules, Telnyx texting, Settings."})
		return
	}
	if err := telnyx.Verify(pub, raw, r.Header.Get(telnyx.SignatureHeader), r.Header.Get(telnyx.TimestampHeader), s.now()); err != nil {
		writeJSON(w, httpUnauthorized, map[string]string{"code": "bad_signature", "message": err.Error() + "."})
		return
	}
	env, err := telnyx.ParseEnvelope(raw)
	if err != nil {
		writeJSON(w, httpBadRequest, map[string]string{"code": "invalid_input", "message": err.Error() + "."})
		return
	}
	stored, links, err := telnyx.StripMediaURLs(raw)
	if err != nil {
		writeJSON(w, httpBadRequest, map[string]string{"code": "invalid_input", "message": err.Error() + "."})
		return
	}
	if env.Data.EventType != telnyx.EventReceived {
		// Outbound webhooks repeat the core share links the module sent; none is kept.
		links = nil
	}
	if err := s.insertInbox(r.Context(), env, stored, links); err != nil {
		s.c.Log.Printf("texting-telnyx: inbox insert failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "unavailable", "message": "The webhook couldn't be stored. Telnyx will send it again."})
		return
	}
	s.Wake()
	writeJSON(w, httpOK, map[string]string{"status": "ok"})
}

// Wake asks the worker to work the inbox now rather than at its next interval.
func (s *Server) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// insertInbox commits the delivery and its staged picture rows before the webhook is
// acknowledged. Telnyx's event id dedupes a webhook Telnyx sends again.
func (s *Server) insertInbox(ctx context.Context, env telnyx.Envelope, stored []byte, links []string) error {
	if s.c.DB == nil {
		return errors.New("module database is unavailable")
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := uuid.NewString()
	res, err := tx.ExecContext(ctx, `INSERT INTO webhook_inbox(id,telnyx_event_id,event_type,received_at,status,payload,next_attempt_at)
 VALUES($1,$2,$3,$4,$5,$6::jsonb,$4) ON CONFLICT(telnyx_event_id) DO NOTHING`,
		id, env.Data.ID, env.Data.EventType, s.now(), inboxReceived, string(stored))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == int64(zero) {
		return tx.Commit()
	}
	for i, link := range links {
		state := mediaPending
		var source any = link
		if strings.TrimSpace(link) == "" {
			state, source = mediaExpired, nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO staged_media(ref,inbox_id,position,source_url,state,created_at) VALUES($1,$2,$3,$4,$5,$6)`,
			mediaRef(env.Data.ID, i), id, i, source, state, s.now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// mediaRef is the opaque, stable reference texting passes back to the media operation.
func mediaRef(eventID string, position int) string {
	return "telnyx-media:" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(eventID+":"+strconv.Itoa(position))).String()
}

// pushContractEvent posts the binding contract event envelope to the core, which
// delivers it to every linked texting consumer. The event id is stable across
// retries, so a consumer sees each event once.
func (s *Server) pushContractEvent(ctx context.Context, event string, data map[string]any, eventID string) error {
	body, err := json.Marshal(map[string]any{
		"contract":    smsContract,
		"event":       event,
		"event_id":    eventID,
		"occurred_at": s.now().UTC().Format(time.RFC3339Nano),
		"data":        data,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.c.Core, "/")+"/api/v1/modules/contracts/"+smsContract+"/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Idempotency-Key", eventID)
	req.Header.Set("Authorization", "Bearer "+s.c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != httpNoContent && resp.StatusCode != httpOK && resp.StatusCode != httpCreated {
		return &coreError{Status: resp.StatusCode, Code: "contract_event_failed", Detail: "push failed", Path: "/contracts/" + smsContract + "/events"}
	}
	return nil
}
