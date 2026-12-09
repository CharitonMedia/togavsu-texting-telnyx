// Package faketelnyx is a local stand-in for the Telnyx Messaging API v2, built from
// Telnyx's published reference: the messaging profile's phone numbers, POST
// /v2/messages, webhooks signed with Ed25519 over "timestamp|payload", and inbound
// media links that expire. No test reaches api.telnyx.com; every call is answered here.
package faketelnyx

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/telnyx"
	"github.com/google/uuid"
)

// Request is one recorded HTTP exchange against the fake.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// Sent is one message the fake accepted on POST /v2/messages.
type Sent struct {
	ID                 string
	From               string
	To                 string
	Text               string
	MediaURLs          []string
	MessagingProfileID string
}

// Refusal is a scripted Telnyx error answer.
type Refusal struct {
	HTTPStatus int
	Code       string
	Title      string
	Detail     string
}

type number struct {
	ID      string
	E164    string
	Profile string
}

type media struct {
	ContentType string
	Body        []byte
	Signature   string
	Expired     bool
	Fetches     int
}

// Server is a local Telnyx API. Its API key and webhook signing key are generated
// at start; neither is ever a real credential.
type Server struct {
	URL string

	srv  *httptest.Server
	host string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	key  string

	mu       sync.Mutex
	requests []Request
	numbers  []number
	pageSize int
	sent     []Sent
	refuse   []Refusal
	media    map[string]*media
}

// Start launches the fake on a loopback listener and registers cleanup.
func Start(t testing.TB) *Server {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("faketelnyx: key: %v", err)
	}
	s := &Server{priv: priv, pub: pub, key: "KEY" + strings.ReplaceAll(uuid.NewString(), "-", ""), pageSize: defaultPages, media: map[string]*media{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.srv.URL
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatalf("faketelnyx: parse URL: %v", err)
	}
	s.host = u.Host
	t.Cleanup(s.srv.Close)
	return s
}

// APIKey is the generated key the fake accepts as a bearer token.
func (s *Server) APIKey() string { return s.key }

// PublicKey is the webhook public key as the Telnyx portal shows it: base64 of the
// raw 32-byte Ed25519 key.
func (s *Server) PublicKey() string { return base64.StdEncoding.EncodeToString(s.pub) }

// AddNumber puts a number on a messaging profile.
func (s *Server) AddNumber(profileID, id, e164 string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.numbers = append(s.numbers, number{ID: id, E164: e164, Profile: profileID})
}

// SetPageSize caps page[size] so paging can be tested.
func (s *Server) SetPageSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageSize = n
}

// RefuseNext makes the next POST /v2/messages answer with this error.
func (s *Server) RefuseNext(r Refusal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = append(s.refuse, r)
}

// Sent returns every message the fake accepted.
func (s *Server) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Sent, len(s.sent))
	copy(out, s.sent)
	return out
}

// Requests returns every request the fake answered, oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, len(s.requests))
	copy(out, s.requests)
	return out
}

// AddMedia stores an inbound file and returns its expiring link, shaped like a
// presigned object link.
func (s *Server) AddMedia(contentType string, body []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := uuid.NewString()
	sig := strings.ReplaceAll(uuid.NewString(), "-", "")
	s.media[id] = &media{ContentType: contentType, Body: append([]byte(nil), body...), Signature: sig}
	q := url.Values{"X-Amz-Expires": {"600"}, "X-Amz-Signature": {sig}}
	return s.URL + "/media/" + id + "?" + q.Encode()
}

// ExpireMedia makes every stored media link answer as expired from now on.
func (s *Server) ExpireMedia() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.media {
		m.Expired = true
	}
}

// MediaFetches is how many times a media link was fetched while it still worked.
func (s *Server) MediaFetches() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := zero
	for _, m := range s.media {
		n += m.Fetches
	}
	return n
}

// Client returns an http.Client that refuses every host but this fake's listener.
func (s *Server) Client() *http.Client {
	return &http.Client{Transport: &hostGuard{allowed: s.host}}
}

type hostGuard struct{ allowed string }

func (g *hostGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || !HostAllowed(g.allowed, req.URL.Host) {
		return nil, fmt.Errorf("faketelnyx: refuse host %q", hostOf(req))
	}
	return http.DefaultTransport.RoundTrip(req)
}

func hostOf(req *http.Request) string {
	if req.URL == nil {
		return ""
	}
	return req.URL.Host
}

// HostAllowed accepts the exact host or its localhost and 127.0.0.1 twin.
func HostAllowed(allowed, got string) bool {
	if got == allowed {
		return true
	}
	ah, ap, errA := net.SplitHostPort(allowed)
	gh, gp, errG := net.SplitHostPort(got)
	if errA != nil || errG != nil || ap != gp {
		return false
	}
	pair := map[string]bool{"127.0.0.1": true, "localhost": true}
	a, b := strings.ToLower(ah), strings.ToLower(gh)
	return a == b || (pair[a] && pair[b])
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, int64(maxBody)))
	_ = r.Body.Close()
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone(), Body: body})
	s.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/media/"):
		s.serveMedia(w, r)
	case !s.authorized(r):
		apiError(w, http.StatusUnauthorized, "10009", "Authentication failed", "The API key is missing or wrong.")
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v2/messaging_profiles/") && strings.HasSuffix(r.URL.Path, "/phone_numbers"):
		s.listNumbers(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v2/messages":
		s.sendMessage(w, body)
	default:
		apiError(w, http.StatusNotFound, "10005", "Resource not found", "The fake has no such route.")
	}
}

func (s *Server) authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+s.key
}

func apiError(w http.ResponseWriter, status int, code, title, detail string) {
	writeJSON(w, status, map[string]any{"errors": []map[string]any{{"code": code, "title": title, "detail": detail}}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// listNumbers is GET /v2/messaging_profiles/{id}/phone_numbers with
// page[number] and page[size], answered with data and meta like Telnyx.
func (s *Server) listNumbers(w http.ResponseWriter, r *http.Request) {
	profile := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v2/messaging_profiles/"), "/phone_numbers")
	page, err := strconv.Atoi(r.URL.Query().Get("page[number]"))
	if err != nil || page < one {
		page = one
	}
	s.mu.Lock()
	size := s.pageSize
	if asked, err := strconv.Atoi(r.URL.Query().Get("page[size]")); err == nil && asked > zero && asked < size {
		size = asked
	}
	var mine []number
	found := false
	for _, n := range s.numbers {
		if n.Profile == profile {
			mine = append(mine, n)
			found = true
		}
	}
	s.mu.Unlock()
	if !found {
		apiError(w, http.StatusNotFound, "10005", "Resource not found", "The messaging profile wasn't found.")
		return
	}
	total := (len(mine) + size - one) / size
	start := (page - one) * size
	data := []map[string]any{}
	for i := start; i < len(mine) && i < start+size; i++ {
		n := mine[i]
		data = append(data, map[string]any{
			"record_type": "messaging_phone_number", "id": n.ID, "phone_number": n.E164,
			"messaging_profile_id": n.Profile, "country_code": "US", "type": "longcode",
			"features": map[string]any{"sms": map[string]any{"domestic_two_way": true}, "mms": map[string]any{"domestic_two_way": true}},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "meta": map[string]any{
		"page_number": page, "page_size": size, "total_pages": total, "total_results": len(mine),
	}})
}

// sendMessage is POST /v2/messages.
func (s *Server) sendMessage(w http.ResponseWriter, body []byte) {
	var in struct {
		From               string   `json:"from"`
		To                 string   `json:"to"`
		Text               string   `json:"text"`
		MediaURLs          []string `json:"media_urls"`
		MessagingProfileID string   `json:"messaging_profile_id"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		apiError(w, http.StatusBadRequest, "10015", "Bad Request", "The body isn't JSON.")
		return
	}
	s.mu.Lock()
	if len(s.refuse) > zero {
		r := s.refuse[zero]
		s.refuse = s.refuse[one:]
		s.mu.Unlock()
		apiError(w, r.HTTPStatus, r.Code, r.Title, r.Detail)
		return
	}
	onProfile := false
	for _, n := range s.numbers {
		if n.E164 == in.From && n.Profile == in.MessagingProfileID {
			onProfile = true
		}
	}
	if !onProfile || !strings.HasPrefix(in.To, "+") {
		s.mu.Unlock()
		apiError(w, http.StatusUnprocessableEntity, "40305", "Invalid 'from' address", "The from number isn't on the messaging profile.")
		return
	}
	msg := Sent{ID: uuid.NewString(), From: in.From, To: in.To, Text: in.Text, MediaURLs: append([]string(nil), in.MediaURLs...), MessagingProfileID: in.MessagingProfileID}
	s.sent = append(s.sent, msg)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"data": s.outbound(msg, "queued", nil, "", "", nil)})
}

func (s *Server) outbound(m Sent, status string, at *time.Time, cost, currency string, errs []map[string]any) map[string]any {
	kind := "SMS"
	mediaOut := []map[string]any{}
	for _, link := range m.MediaURLs {
		kind = "MMS"
		mediaOut = append(mediaOut, map[string]any{"url": link, "content_type": nil, "size": nil, "hash_sha256": nil})
	}
	var costOut any
	if cost != "" {
		costOut = map[string]any{"amount": cost, "currency": currency}
	}
	if errs == nil {
		errs = []map[string]any{}
	}
	out := map[string]any{
		"record_type": "message", "direction": "outbound", "id": m.ID, "type": kind,
		"messaging_profile_id": m.MessagingProfileID,
		"from":                 map[string]any{"phone_number": m.From, "carrier": "Telnyx", "line_type": "Wireless"},
		"to":                   []map[string]any{{"phone_number": m.To, "status": status, "carrier": "Synthetic Wireless", "line_type": "Wireless"}},
		"text":                 m.Text, "media": mediaOut, "cost": costOut, "errors": errs,
		"encoding": "GSM-7", "parts": one, "tags": []string{},
	}
	if at != nil {
		out["completed_at"] = at.UTC().Format(time.RFC3339Nano)
	}
	return out
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/media/")
	s.mu.Lock()
	m := s.media[id]
	ok := m != nil && !m.Expired && r.URL.Query().Get("X-Amz-Signature") == m.Signature
	if ok {
		m.Fetches++
	}
	var ct string
	var b []byte
	if ok {
		ct, b = m.ContentType, append([]byte(nil), m.Body...)
	}
	s.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Request has expired</Message></Error>`)
		return
	}
	w.Header().Set("Content-Type", ct)
	_, _ = w.Write(b)
}

// Webhook is a webhook body the fake built, with its event id.
type Webhook struct {
	EventID string
	Body    []byte
}

func (s *Server) webhook(eventType string, payload map[string]any) Webhook {
	id := uuid.NewString()
	body, _ := json.Marshal(map[string]any{
		"data": map[string]any{
			"record_type": "event", "event_type": eventType, "id": id,
			"occurred_at": time.Now().UTC().Format(time.RFC3339Nano), "payload": payload,
		},
		"meta": map[string]any{"attempt": one, "delivered_to": "https://firm.example/hooks/texting-telnyx/telnyx"},
	})
	return Webhook{EventID: id, Body: body}
}

// Received builds a message.received webhook from an outside number to a firm number.
func (s *Server) Received(profileID, from, to, text string, mediaLinks ...string) Webhook {
	mediaOut := []map[string]any{}
	kind := "SMS"
	for _, link := range mediaLinks {
		kind = "MMS"
		mediaOut = append(mediaOut, map[string]any{"url": link, "content_type": "image/jpeg", "size": one, "hash_sha256": nil})
	}
	return s.webhook(telnyx.EventReceived, map[string]any{
		"record_type": "message", "direction": "inbound", "id": uuid.NewString(), "type": kind,
		"messaging_profile_id": profileID,
		"from":                 map[string]any{"phone_number": from, "carrier": "Synthetic Wireless", "line_type": "Wireless"},
		"to":                   []map[string]any{{"phone_number": to, "status": "webhook_delivered", "carrier": "Telnyx", "line_type": "Wireless"}},
		"text":                 text, "media": mediaOut,
		"received_at": time.Now().UTC().Format(time.RFC3339Nano), "cost": nil, "errors": []any{},
		"encoding": "GSM-7", "parts": one, "tags": []string{},
	})
}

// Status builds message.sent or message.finalized for a message the fake accepted.
// Each Refusal in errs becomes one entry of the message's errors list.
func (s *Server) Status(eventType, messageID, status, cost, currency string, errs ...Refusal) (Webhook, error) {
	s.mu.Lock()
	var msg *Sent
	for i := range s.sent {
		if s.sent[i].ID == messageID {
			m := s.sent[i]
			msg = &m
		}
	}
	s.mu.Unlock()
	if msg == nil {
		return Webhook{}, fmt.Errorf("faketelnyx: no sent message %s", messageID)
	}
	var list []map[string]any
	for _, e := range errs {
		list = append(list, map[string]any{"code": e.Code, "title": e.Title, "detail": e.Detail})
	}
	now := time.Now()
	return s.webhook(eventType, s.outbound(*msg, status, &now, cost, currency, list)), nil
}

// Sign signs a webhook body for a telnyx-timestamp, as Telnyx does.
func (s *Server) Sign(body []byte, at time.Time) (signature, timestamp string) {
	timestamp = strconv.FormatInt(at.Unix(), ten)
	return telnyx.Sign(s.priv, body, timestamp), timestamp
}
