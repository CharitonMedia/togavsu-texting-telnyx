// Package textingtelnyx is the Telnyx texting provider module for Togavsu. It
// provides sms.provider.v1 to the texting module through the core and never talks to
// texting by address.
package textingtelnyx

import (
	"context"
	"database/sql"
	"embed"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// ID is the module id from the manifest.
const ID = "texting-telnyx"

// Version is the module version from the manifest.
const Version = "1.1.2"

// Prefix is where the core serves the module's pages.
const Prefix = "/m/" + ID

// HookPath is where the core takes Telnyx's webhooks for this module, under the
// firm's Togavsu web address.
const HookPath = "/hooks/" + ID + "/telnyx"

//go:embed package
var packageFS embed.FS

//go:embed pages
var pagesFS embed.FS

// Files returns the package files (manifest and migrations) by package path.
func Files() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(packageFS, "package", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := packageFS.ReadFile(p)
		if err != nil {
			return err
		}
		out[strings.TrimPrefix(p, "package/")] = b
		return nil
	})
	return out, err
}

// Config is what the container gets: the core's address, its secrets and its own DB.
type Config struct {
	Core          string
	Token         string
	WebhookSecret string
	DB            *sql.DB
	HTTP          *http.Client
	Now           func() time.Time
	Log           *log.Logger

	// TelnyxAPIBase is the Telnyx API root (without /v2). Empty uses Telnyx's host.
	TelnyxAPIBase string

	// ContractCallMaxBytes overrides the core runtime limit reader for isolated tests.
	// By default it reads modules.contract_call_max_bytes using this module's bearer.
	ContractCallMaxBytes func(context.Context) (int64, error)
}

// Server is the module's HTTP server and inbox worker.
type Server struct {
	c     Config
	wake  chan struct{}
	hosts []string

	keyMu sync.Mutex
	key   hookKey
}

// New returns the server.
func New(c Config) *Server {
	if c.HTTP == nil {
		c.HTTP = modulekit.HTTPClient()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = log.New(io.Discard, "", zero)
	}
	if c.TelnyxAPIBase == "" {
		c.TelnyxAPIBase = defaultTelnyxAPIBase
	}
	s := &Server{c: c, wake: make(chan struct{}, one), hosts: manifestHosts()}
	if s.c.ContractCallMaxBytes == nil {
		s.c.ContractCallMaxBytes = s.contractCallMaxBytes
	}
	return s
}

// manifestHosts are the network hosts the manifest declares; inbound media may come
// only from them.
func manifestHosts() []string {
	raw, err := packageFS.ReadFile("package/togavsu-module.yaml")
	if err != nil {
		return nil
	}
	m, err := modulekit.ParseManifest(raw)
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range m.Network {
		out = append(out, strings.ToLower(n.Host))
	}
	return out
}

func (s *Server) now() time.Time { return s.c.Now() }

// Handler serves every page, JSON endpoint, contract operation and webhook.
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	for _, rt := range s.routes() {
		m.HandleFunc(rt.Method+" "+rt.Path, rt.handler)
	}
	m.HandleFunc("POST /hooks/telnyx", s.telnyxHook)
	m.HandleFunc("POST /events", s.events)
	m.HandleFunc("POST /contracts/sms/numbers", s.contractNumbers)
	m.HandleFunc("POST /contracts/sms/send", s.contractSend)
	m.HandleFunc("POST /contracts/sms/media", s.contractMedia)
	m.HandleFunc("POST /contracts/sms/media_filed", s.contractMediaFiled)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	m.HandleFunc("GET /static/{name}", s.static)
	// The setup bar's and Customize buttons' forms (layouts.go).
	m.HandleFunc("POST /layout/{action}", s.layoutForms)
	return m
}
