package textingtelnyx

import (
	"bytes"
	"context"
	"crypto/ed25519"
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
	// The receive time and the exact bytes are taken before anything is parsed, for
	// the event's carrier record.
	at := s.now()
	raw, err := readBounded(r.Body, int64(maxBodyBytes))
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"code": "too_large", "message": "The webhook is too big."})
		return
	}
	sig, ts := r.Header.Get(telnyx.SignatureHeader), r.Header.Get(telnyx.TimestampHeader)
	// Checks that need no key come first, so an unsigned or stale webhook costs no
	// settings read.
	if err := telnyx.CheckHeaders(sig, ts, s.now()); err != nil {
		writeJSON(w, httpUnauthorized, map[string]string{"code": "bad_signature", "message": err.Error() + "."})
		return
	}
	key, err := s.webhookKey(r.Context(), keepCached)
	if err == nil && key.err != nil {
		// Not set up in the kept copy: the admin may have just saved the key.
		key, err = s.webhookKey(r.Context(), readAgain)
	}
	if err != nil {
		s.c.Log.Printf("texting-telnyx: webhook settings: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "unavailable", "message": "The module can't read its settings right now."})
		return
	}
	if key.err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "not_set_up", "message": key.err.Error() + ". An admin enters it in Admin, Modules, Telnyx texting, Settings."})
		return
	}
	verr := telnyx.Verify(key.pub, raw, sig, ts, s.now())
	if errors.Is(verr, telnyx.ErrBadSignature) {
		// The admin may have changed the key: read it again, at most once per
		// webhookKeyRecheck, and try the new key.
		if fresh, err := s.webhookKey(r.Context(), webhookKeyRecheck); err == nil && fresh.err == nil && !fresh.pub.Equal(key.pub) {
			verr = telnyx.Verify(fresh.pub, raw, sig, ts, s.now())
		}
	}
	if verr != nil {
		writeJSON(w, httpUnauthorized, map[string]string{"code": "bad_signature", "message": verr.Error() + "."})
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
	record := s.webhookRecord(env.Data.EventType, at, r.Header, raw)
	if err := s.insertInbox(r.Context(), env, stored, links, at, record); err != nil {
		s.c.Log.Printf("texting-telnyx: inbox insert failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "unavailable", "message": "The webhook couldn't be stored. Telnyx will send it again."})
		return
	}
	s.Wake()
	writeJSON(w, httpOK, map[string]string{"status": "ok"})
}

// webhookRecord is the carrier record of a verified webhook that becomes a
// contract event: its exact bytes and Telnyx's signing headers, with
// signature_verified true because Verify passed on these bytes. An outbound
// webhook that repeats a file share link the module sent gets none, since no
// event may carry that link; the log says so without the body.
func (s *Server) webhookRecord(eventType string, at time.Time, h http.Header, raw []byte) *carrierRecord {
	switch eventType {
	case telnyx.EventReceived:
	case telnyx.EventSent, telnyx.EventFinalized:
		if telnyx.RepeatsLinks(raw) {
			s.c.Log.Printf("texting-telnyx: carrier record left out: the %s webhook repeats a file share link", eventType)
			return nil
		}
	default:
		return nil
	}
	return s.newCarrierRecord(sourceWebhook, eventType+" webhook", at, h, webhookRecordHeaders, raw, true)
}

// hookKey is the webhook public key kept in memory, as read from the core at at.
// err is why the saved setting can't be used (not set, or unreadable).
type hookKey struct {
	loaded bool
	pub    ed25519.PublicKey
	err    error
	at     time.Time
}

// How old the in-memory key may be for webhookKey to return it without a read.
var (
	keepCached = -time.Duration(one) // any age
	readAgain  = time.Duration(zero) // always read
)

// webhookKey returns the in-memory webhook public key when one is kept and is
// younger than maxAge (keepCached: any age), and otherwise reads the settings from
// the core. A settings read that fails keeps the old copy. Each worker pass also
// refreshes the copy from the settings it reads anyway.
func (s *Server) webhookKey(ctx context.Context, maxAge time.Duration) (hookKey, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if s.key.loaded && (maxAge < readAgain || s.now().Sub(s.key.at) < maxAge) {
		return s.key, nil
	}
	settings, err := s.loadSettingsMap(ctx)
	if err != nil {
		return hookKey{}, err
	}
	s.key = parseHookKey(settings, s.now())
	return s.key, nil
}

// noteSettings refreshes the in-memory webhook key from settings already read.
func (s *Server) noteSettings(settings map[string]string) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	s.key = parseHookKey(settings, s.now())
}

func parseHookKey(settings map[string]string, at time.Time) hookKey {
	pub, err := telnyx.ParsePublicKey(settings["webhook_public_key"])
	return hookKey{loaded: true, pub: pub, err: err, at: at}
}

// Wake asks the worker to work the inbox now rather than at its next interval.
func (s *Server) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// insertInbox commits the delivery, its staged picture rows and its carrier record
// before the webhook is acknowledged. Telnyx's event id dedupes a webhook Telnyx
// sends again; the first delivery's record is the one kept. The record waits in
// carrier_records only until the row's event goes out.
func (s *Server) insertInbox(ctx context.Context, env telnyx.Envelope, stored []byte, links []string, at time.Time, record *carrierRecord) error {
	recordJSON, err := carrierRecordJSON(record)
	if err != nil {
		return err
	}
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
		id, env.Data.ID, env.Data.EventType, at, inboxReceived, string(stored))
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
	if recordJSON != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO carrier_records(inbox_id,record) VALUES($1,$2::jsonb)`, id, string(recordJSON)); err != nil {
			return err
		}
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
