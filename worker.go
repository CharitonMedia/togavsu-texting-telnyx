package textingtelnyx

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/google/uuid"
)

func settingInt(settings map[string]string, key string) (int, error) {
	n, err := strconv.Atoi(settings[key])
	if err != nil || n < one {
		return zero, fmt.Errorf("the %s setting must be a whole number of at least 1", key)
	}
	return n, nil
}

func settingSeconds(settings map[string]string, key string) (time.Duration, error) {
	n, err := settingInt(settings, key)
	if err != nil {
		return time.Duration(zero), err
	}
	return time.Duration(n) * second, nil
}

// RunWorker works the inbox every inbox_interval_seconds (default 15), and at once
// whenever a webhook comes in. It runs on the serve process's background context.
func (s *Server) RunWorker(ctx context.Context) {
	// Before the first successful core read, pace retries with the manifest default.
	raw, err := packageFS.ReadFile("package/togavsu-module.yaml")
	if err != nil {
		s.c.Log.Printf("texting-telnyx: worker manifest: %v", err)
		return
	}
	manifest, err := modulekit.ParseManifest(raw)
	if err != nil {
		s.c.Log.Printf("texting-telnyx: worker manifest: %v", err)
		return
	}
	defaults := map[string]string{}
	for _, setting := range manifest.Settings {
		defaults[setting.Key] = setting.Default
	}
	interval, err := settingSeconds(defaults, "inbox_interval_seconds")
	if err != nil {
		s.c.Log.Printf("texting-telnyx: worker interval: %v", err)
		return
	}
	for ctx.Err() == nil {
		if next, err := s.workPass(ctx); err != nil {
			if ctx.Err() == nil {
				s.c.Log.Printf("texting-telnyx: worker: %v", err)
			}
		} else {
			interval = next
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// workPass reads settings once, works every due inbox row and clears old data.
func (s *Server) workPass(ctx context.Context) (time.Duration, error) {
	settings, err := s.loadSettingsMap(ctx)
	if err != nil {
		return time.Duration(zero), err
	}
	s.noteSettings(settings)
	interval, err := settingSeconds(settings, "inbox_interval_seconds")
	if err != nil {
		return time.Duration(zero), err
	}
	for ctx.Err() == nil {
		did, err := s.processNextInbox(ctx, settings)
		if err != nil {
			return interval, err
		}
		if !did {
			break
		}
	}
	return interval, s.cleanup(ctx, settings)
}

// ProcessNextInbox works one due inbox row with current settings.
func (s *Server) ProcessNextInbox(ctx context.Context) (bool, error) {
	settings, err := s.loadSettingsMap(ctx)
	if err != nil {
		return false, err
	}
	return s.processNextInbox(ctx, settings)
}

// processNextInbox claims one due row with SKIP LOCKED, stages its pictures, and
// pushes one contract event for it. A failed push or fetch leaves the row to retry
// at the next interval with the same event id.
func (s *Server) processNextInbox(ctx context.Context, settings map[string]string) (bool, error) {
	ctx = context.WithValue(ctx, settingsSnapshotKey{}, settings)
	interval, err := settingSeconds(settings, "inbox_interval_seconds")
	if err != nil {
		return false, err
	}
	if s.c.DB == nil {
		return false, errors.New("module database unavailable")
	}
	tx, err := s.c.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var id, eventID, eventType string
	var raw []byte
	var tries int
	var receivedAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT id,telnyx_event_id,event_type,payload,retry_count,received_at FROM webhook_inbox
 WHERE status IN ('received','retrying') AND next_attempt_at<=$1 ORDER BY received_at,id FOR UPDATE SKIP LOCKED LIMIT 1`, s.now()).Scan(&id, &eventID, &eventType, &raw, &tries, &receivedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	status, detail, workErr := inboxProcessed, "", s.work(ctx, tx, id, eventID, eventType, raw, receivedAt)
	var processed any = s.now()
	retries := zero
	switch {
	case errors.Is(workErr, errIgnored):
		status = inboxIgnored
	case workErr != nil && tries+one >= inboxMaxAttempts:
		// The error names no key or link: Telnyx and transport errors are reduced
		// to their status, and core errors to their path and code.
		status, processed, retries = inboxFailed, nil, one
		detail = fmt.Sprintf("Stopped after %d tries. The module log has the last error.", tries+one)
		s.c.Log.Printf("texting-telnyx: inbox %s %s stopped after %d tries: %v", eventType, eventID, tries+one, workErr)
	case workErr != nil:
		status, processed, retries = inboxRetrying, nil, one
		detail = "Not finished; the module tries again at its next pass."
		s.c.Log.Printf("texting-telnyx: inbox %s: %v", eventType, workErr)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE webhook_inbox SET status=$2,status_detail=$3,processed_at=$4,retry_count=retry_count+$5,next_attempt_at=$6 WHERE id=$1`,
		id, status, detail, processed, retries, s.now().Add(interval)); err != nil {
		return false, err
	}
	if status != inboxRetrying {
		// The carrier record has gone out in the event, or never will: it isn't kept.
		if _, err := tx.ExecContext(ctx, `DELETE FROM carrier_records WHERE inbox_id=$1`, id); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

var errIgnored = errors.New("not a texting event")

func (s *Server) work(ctx context.Context, tx *sql.Tx, id, eventID, eventType string, raw []byte, hookAt time.Time) error {
	var env telnyx.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return errIgnored
	}
	msg, err := telnyx.ParseMessage(env.Data.Payload)
	if err != nil {
		return errIgnored
	}
	record, err := carrierRecordOf(ctx, tx, id)
	if err != nil {
		return err
	}
	// The webhook's receive time, for a time Telnyx doesn't give.
	hookTime := hookAt.UTC().Format(time.RFC3339Nano)
	contractEventID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("telnyx-event:"+eventID)).String()
	switch eventType {
	case telnyx.EventReceived:
		refs, err := s.stage(ctx, tx, id)
		if err != nil {
			return err
		}
		to := msg.FirstTo().PhoneNumber
		numberID, err := s.numberID(ctx, to)
		if err != nil {
			return err
		}
		receivedAt := msg.ReceivedAt
		if receivedAt == "" {
			receivedAt = env.Data.OccurredAt
		}
		if receivedAt == "" {
			receivedAt = hookTime
		}
		return s.pushContractEvent(ctx, eventReceived, map[string]any{
			"provider":            ID,
			"provider_message_id": msg.ID,
			"provider_number_id":  numberID,
			"from_e164":           msg.From.PhoneNumber,
			"to_e164":             to,
			"body":                msg.Text,
			"media_refs":          refs,
			"received_at":         receivedAt,
			"carrier_record":      record,
		}, contractEventID)
	case telnyx.EventSent, telnyx.EventFinalized:
		data := statusData(msg)
		data["status_at"] = telnyx.StatusTime(eventType, env.Data.OccurredAt, msg)
		if data["status_at"] == "" {
			data["status_at"] = hookTime
		}
		data["carrier_record"] = record
		return s.pushContractEvent(ctx, eventStatus, data, contractEventID)
	default:
		return errIgnored
	}
}

// carrierRecordOf is the inbox row's carrier record as stored, or nil (JSON null)
// when it has none.
func carrierRecordOf(ctx context.Context, tx *sql.Tx, inboxID string) (json.RawMessage, error) {
	var record []byte
	err := tx.QueryRowContext(ctx, `SELECT record FROM carrier_records WHERE inbox_id=$1`, inboxID).Scan(&record)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(record), nil
}

// statusData is message.status for a Telnyx message.sent or message.finalized. A
// 10DLC refusal is failed, with Telnyx's error in plain words.
func statusData(msg telnyx.Message) map[string]any {
	status := telnyx.Status(msg.FirstTo().Status)
	var code, text any
	if first, ok := telnyx.FirstError(msg.Errors); ok {
		code = nullEmpty(first.CodeString())
		text = telnyx.PlainError(first)
		if telnyx.TenDLC(first) {
			status = "failed"
		}
	}
	amount, currency := msg.CostAmount()
	return map[string]any{
		"provider_message_id": msg.ID,
		"status":              status,
		"error_code":          code,
		"error_text":          text,
		"cost":                nullEmpty(amount),
		"currency":            nullEmpty(currency),
	}
}

func nullEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// stage copies every pending picture of an inbox row into the module and returns
// the row's media refs in order. The Telnyx link is cleared once it's been used.
func (s *Server) stage(ctx context.Context, tx *sql.Tx, inboxID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT ref,state,COALESCE(source_url,'') FROM staged_media WHERE inbox_id=$1 ORDER BY position`, inboxID)
	if err != nil {
		return nil, err
	}
	type item struct{ ref, state, link string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ref, &it.state, &it.link); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, it)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	refs := []string{}
	for _, it := range items {
		refs = append(refs, it.ref)
		if it.state != mediaPending {
			continue
		}
		limit, err := s.mediaByteLimit(ctx, "application/octet-stream")
		if err != nil {
			return nil, err
		}
		ct, body, state, err := s.fetchMedia(ctx, it.link, limit)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE staged_media SET state=$2,content_type=$3,bytes=$4,source_url=NULL,fetched_at=$5 WHERE ref=$1`,
			it.ref, state, ct, body, s.now()); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// Cleanup clears old data now, as the end of each worker pass does.
func (s *Server) Cleanup(ctx context.Context) error {
	settings, err := s.loadSettingsMap(ctx)
	if err != nil {
		return err
	}
	return s.cleanup(ctx, settings)
}

// cleanup deletes inbox rows and picture copies older than retention_days, and
// failed inbox rows too. A row still being retried stays until it finishes or fails.
// A deleted picture keeps its row, so the media operation answers expired.
func (s *Server) cleanup(ctx context.Context, settings map[string]string) error {
	if s.c.DB == nil {
		return nil
	}
	keep, err := retention(settings)
	if err != nil {
		return err
	}
	cutoff := s.now().Add(-keep)
	if _, err := s.c.DB.ExecContext(ctx, `UPDATE staged_media SET bytes=NULL,source_url=NULL,state=$2 WHERE created_at<$1 AND state<>$2`, cutoff, mediaExpired); err != nil {
		return err
	}
	if _, err := s.c.DB.ExecContext(ctx, `DELETE FROM webhook_inbox WHERE received_at<$1 AND status IN ('processed','ignored','failed')`, cutoff); err != nil {
		return err
	}
	_, err = s.c.DB.ExecContext(ctx, `DELETE FROM contract_request_ids WHERE created_at<$1`, s.now().Add(-time.Duration(contractRequestRetentionDays)*hoursPerDay))
	return err
}
