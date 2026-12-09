package acceptance

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu-texting-telnyx/internal/faketelnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Acceptance suite on the real composed core (pkg/modulekit/coretest). texting-telnyx
// is installed from its signed package and talks only to the local Telnyx fake. A
// throwaway texting fixture consumes sms.provider.v1 through the core and records
// every contract event the core delivers to it.

const fixtureID = "texting"

// Synthetic numbers and profile for Example Law LLC.
const (
	profileID   = "profile-example-law"
	firmNumber  = "+15555550100"
	firmNumID   = "num-example-law-main"
	averyNumber = "+15555550199"
)

type kit struct {
	*coretest.Core
	t          *testing.T
	logs       *syncBuffer
	signed     []byte
	fixture    []byte
	fake       *faketelnyx.Server
	cons       *fixtureConsumer
	server     *textingtelnyx.Server
	stopWorker func()
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fixtureConsumer stands in for the texting module: it records every contract event
// the core delivers, after checking the broker's signatures.
type fixtureConsumer struct {
	mu      sync.Mutex
	events  []map[string]any
	raw     []string
	refused []string
}

// refuse answers a delivery the fixture can't accept and remembers why.
func (f *fixtureConsumer) refuse(w http.ResponseWriter, code int, why string, raw []byte) {
	f.mu.Lock()
	f.refused = append(f.refused, why+": "+string(raw))
	f.mu.Unlock()
	http.Error(w, why, code)
}

func (f *fixtureConsumer) Refused() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.refused, "\n")
}

func (f *fixtureConsumer) Handler(m coretest.Module) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) { f.recordEvent(m, w, r) })
	mux.HandleFunc("GET /home", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body>texting fixture</body></html>")
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	return mux
}

// recordEvent checks the broker's signatures and the sender as texting does, then
// keeps the binding envelope.
func (f *fixtureConsumer) recordEvent(m coretest.Module, w http.ResponseWriter, r *http.Request) {
	sender, raw, err := coretest.ReadDelivery(m, r)
	if err != nil {
		f.refuse(w, http.StatusUnauthorized, "signature: "+err.Error(), nil)
		return
	}
	var ev map[string]any
	if err := json.Unmarshal(raw, &ev); err != nil {
		f.refuse(w, http.StatusBadRequest, "bad json", raw)
		return
	}
	data, _ := ev["data"].(map[string]any)
	if sender != textingtelnyx.ID || ev["contract"] != "sms.provider.v1" || data == nil || ev["event_id"] == "" || ev["occurred_at"] == "" ||
		(ev["event"] == "message.received" && data["provider"] != sender) {
		f.refuse(w, http.StatusBadRequest, "contract envelope mismatch", raw)
		return
	}
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.raw = append(f.raw, string(raw))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"handled":true}`)
}

func (f *fixtureConsumer) Events() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.events...)
}

func (f *fixtureConsumer) Raw() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.raw, "\n")
}

func (f *fixtureConsumer) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

// newKit starts the core, the Telnyx fake, texting-telnyx and the texting fixture,
// and builds both signed packages without installing them.
func newKit(t *testing.T) *kit {
	t.Helper()
	c := coretest.New(t)
	fake := faketelnyx.Start(t)
	fake.AddNumber(profileID, firmNumID, firmNumber)
	k := &kit{Core: c, t: t, logs: &syncBuffer{}, fake: fake, cons: &fixtureConsumer{}}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("module log:\n%s", k.logs.String())
		}
	})
	c.Serve(textingtelnyx.ID, func(m coretest.Module) http.Handler {
		srv := textingtelnyx.New(textingtelnyx.Config{
			Core:          m.CoreURL,
			Token:         m.Token,
			WebhookSecret: m.WebhookSecret,
			DB:            m.DB,
			HTTP:          onlyHosts(fake.URL, m.CoreURL),
			Log:           log.New(k.logs, "", 0),
			TelnyxAPIBase: fake.URL,
			MediaOrigins:  []string{fake.URL},
		})
		k.server = srv
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); srv.RunWorker(ctx) }()
		var once sync.Once
		k.stopWorker = func() { once.Do(func() { cancel(); <-done }) }
		t.Cleanup(k.stopWorker)
		return srv.Handler()
	})
	c.Serve(fixtureID, func(m coretest.Module) http.Handler {
		return k.cons.Handler(m)
	})
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := textingtelnyx.Files()
	if err != nil {
		t.Fatal(err)
	}
	if k.signed, _, err = modulekit.BuildInstallable(priv, files); err != nil {
		t.Fatal(err)
	}
	if k.fixture, err = modulekit.Build(priv, fixtureFiles()); err != nil {
		t.Fatal(err)
	}
	c.TrustKey("texting-telnyx acceptance key", pub)
	return k
}

// installed installs both modules, approves them, links sms.provider.v1 and enters
// the Telnyx settings the way an admin does, in Admin, Modules.
func installed(t *testing.T, interval string) *kit {
	t.Helper()
	k := newKit(t)
	k.Install(k.signed)
	k.Install(k.fixture)
	k.ApproveAll(textingtelnyx.ID)
	k.ApproveAll(fixtureID)
	k.Admin.Must(http.StatusCreated, "POST", "/api/v1/modules/contract-links", map[string]any{
		"contract": "sms.provider.v1", "consumer_id": fixtureID, "provider_id": textingtelnyx.ID,
	})
	values := map[string]string{
		"telnyx_api_key":       k.fake.APIKey(),
		"messaging_profile_id": profileID,
		"webhook_public_key":   k.fake.PublicKey(),
	}
	if interval != "" {
		values["inbox_interval_seconds"] = interval
	}
	k.Admin.Must(http.StatusOK, "PUT", "/api/v1/modules/"+textingtelnyx.ID+"/settings", values)
	return k
}

func fixtureFiles() map[string][]byte {
	return map[string][]byte{
		modulekit.ManifestFile: []byte(`id: texting
name: Texting Fixture
version: "1.0.0"
author: Chariton Media
homepage: https://example.test/texting-fixture
license: Same as Togavsu
price: Free
container:
  image: ghcr.io/charitonmedia/togavsu-texting-fixture
  digest: sha256:0000000000000000000000000000000000000000000000000000000000000000
  port: 8080
  events: /events
consumes:
  - contract: sms.provider.v1
permissions:
  - scope: contracts:call
    reason: Call the texting provider in acceptance tests.
  - scope: events:read
    reason: Receive contract events from the linked provider.
tabs:
  - id: home
    title: Fixture
    placement: home
    path: /home
`),
	}
}

// onlyHosts refuses every host but the Telnyx fake and the core, so no test can
// reach Telnyx.
func onlyHosts(bases ...string) *http.Client {
	var hosts []string
	for _, b := range bases {
		u, err := url.Parse(b)
		if err != nil {
			panic(err)
		}
		hosts = append(hosts, u.Host)
	}
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		for _, h := range hosts {
			if r.URL != nil && faketelnyx.HostAllowed(h, r.URL.Host) {
				return http.DefaultTransport.RoundTrip(r)
			}
		}
		return nil, fmt.Errorf("acceptance: refuse host %q", r.URL.Host)
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (k *kit) want(r coretest.Resp, code int) coretest.Resp {
	k.t.Helper()
	if r.Code != code {
		k.t.Fatalf("status %d, want %d: %s", r.Code, code, r.Body)
	}
	return r
}

func (k *kit) moduleCount(q string, args ...any) int {
	k.t.Helper()
	var n int
	if err := k.ModuleDB(textingtelnyx.ID).QueryRow(q, args...).Scan(&n); err != nil {
		k.t.Fatalf("%s: %v", q, err)
	}
	return n
}

// postHook posts body to the core's public webhook address for the module, with the
// Telnyx headers when they're set.
func (k *kit) postHook(body []byte, sig, ts string) coretest.Resp {
	k.t.Helper()
	hdr := []string{"Content-Type", "application/json"}
	if sig != "" {
		hdr = append(hdr, "telnyx-signature-ed25519", sig)
	}
	if ts != "" {
		hdr = append(hdr, "telnyx-timestamp", ts)
	}
	return k.NewClient().Raw("POST", textingtelnyx.HookPath, body, hdr...)
}

func (k *kit) postSigned(wh faketelnyx.Webhook) coretest.Resp {
	k.t.Helper()
	sig, ts := k.fake.Sign(wh.Body, time.Now())
	return k.postHook(wh.Body, sig, ts)
}

// process works every due inbox row now, as the worker's pass does.
func (k *kit) process() {
	k.t.Helper()
	for {
		did, err := k.server.ProcessNextInbox(context.Background())
		if err != nil {
			k.t.Fatal(err)
		}
		if !did {
			return
		}
	}
}

// deliverAndWait pumps contract events to the fixture until it holds want events.
// There is no deadline.
func (k *kit) deliverAndWait(want int) {
	k.t.Helper()
	for i := 1; ; i++ {
		k.DeliverEvents()
		if k.cons.Count() >= want {
			return
		}
		if i%500 == 0 {
			// Still waiting: say why, so a stuck run can be read from its output.
			k.t.Logf("waiting for %d events, have %d; refused deliveries:\n%s\nmodule log:\n%s", want, k.cons.Count(), k.cons.Refused(), k.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type contractAnswer struct {
	OK     bool           `json:"ok"`
	Result map[string]any `json:"result"`
	Error  struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// call calls an sms.provider.v1 operation through the core as the texting fixture.
func (k *kit) call(op, requestID string, input any) (contractAnswer, coretest.Resp) {
	k.t.Helper()
	in, err := json.Marshal(input)
	if err != nil {
		k.t.Fatal(err)
	}
	if requestID == "" {
		requestID = uuid.NewString()
	}
	r := k.ModuleClient(fixtureID).Do("POST", "/api/v1/modules/contracts/sms.provider.v1/"+op, map[string]any{
		"request_id": requestID, "input": json.RawMessage(in),
	})
	var out contractAnswer
	if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
		k.t.Fatalf("%s answer is not JSON (%d): %s", op, r.Code, r.Body)
	}
	return out, r
}

// scan reports every place in the core's tables and the module's tables whose text
// holds needle, as schema.table. The core's sealed secret store holds only ciphertext.
func (k *kit) scan(needle string) []string {
	k.t.Helper()
	core, err := sql.Open("pgx", k.DatabaseURL)
	if err != nil {
		k.t.Fatal(err)
	}
	defer core.Close()
	found := scanDB(k.t, core, needle)
	return append(found, scanDB(k.t, k.ModuleDB(textingtelnyx.ID), needle)...)
}

func scanDB(t *testing.T, db *sql.DB, needle string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT table_schema, table_name FROM information_schema.tables
 WHERE table_type='BASE TABLE' AND table_schema NOT IN ('pg_catalog','information_schema')
   AND has_table_privilege(quote_ident(table_schema)||'.'||quote_ident(table_name), 'SELECT')`)
	if err != nil {
		t.Fatal(err)
	}
	var tables [][2]string
	for rows.Next() {
		var s, n string
		if err := rows.Scan(&s, &n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, [2]string{s, n})
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(tables) == 0 {
		t.Fatal("no readable tables")
	}
	var found []string
	for _, tb := range tables {
		var n int
		q := fmt.Sprintf(`SELECT count(*) FROM %q.%q t WHERE strpos(t::text, $1) > 0`, tb[0], tb[1])
		if err := db.QueryRow(q, needle).Scan(&n); err != nil {
			t.Fatalf("%s.%s: %v", tb[0], tb[1], err)
		}
		if n > 0 {
			found = append(found, tb[0]+"."+tb[1])
		}
	}
	return found
}
