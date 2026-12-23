package textingtelnyx

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/url"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

type pageData struct {
	Title   string
	Context string
	CSRF    string
	Viewer  viewer
	Data    any
	// L is the screen's layout (layouts.go); Panel is the panel being drawn.
	L     screen
	Panel string
}

type route struct {
	Method  string
	Path    string
	Summary string
	Admin   bool
	// OpID and Body, when set, make the route a module tool for agents: openapi.json
	// lists its operationId, the context token header as its security, its JSON body
	// and an Idempotency-Key header (layoutapi.go).
	OpID    string
	Body    map[string]any
	h       func(http.ResponseWriter, *http.Request, viewer)
	handler http.HandlerFunc
}

func (s *Server) routes() []route {
	rs := []route{
		{Method: "GET", Path: "/setup", Summary: "Telnyx setup tab", Admin: true, h: s.setupPage},
		{Method: "GET", Path: "/numbers", Summary: "The messaging profile's numbers, as a page", Admin: true, h: s.numbersPage},
		{Method: "GET", Path: "/api/setup", Summary: "Settings (the API key shows only whether it's saved), help text and the inbound webhook path", Admin: true, h: s.setupAPI},
		{Method: "GET", Path: "/api/numbers", Summary: "The messaging profile's numbers from Telnyx", Admin: true, h: s.numbersAPI},
	}
	rs = append(rs, s.layoutRoutes()...)
	for i := range rs {
		rs[i].handler = s.guard(rs[i].Admin, rs[i].h)
		if rs[i].OpID != "" {
			rs[i].handler = s.needsCore(rs[i].handler)
		}
	}
	rs = append(rs,
		route{Method: "GET", Path: "/api/openapi.json", Summary: "This document", handler: s.openapi},
		route{Method: "GET", Path: "/api/{$}", Summary: "API index", handler: s.openapi},
	)
	return rs
}

var pages = template.Must(template.New("pages").Funcs(template.FuncMap{
	"prefix": func() string { return Prefix },
	"link": func(ctx, p string) string {
		return Prefix + p + "?" + url.Values{"context": {ctx}}.Encode()
	},
	"panel": func(d pageData, id string) pageData {
		d.Panel = id
		return d
	},
	"coreCSS": func() string { return modulekit.CoreStylesheet },
}).ParseFS(pagesFS, "pages/*.html"))

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		s.c.Log.Printf("texting-telnyx: page %s: %v", name, err)
		http.Error(w, "the page could not be drawn", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; form-action 'self'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) page(r *http.Request, v viewer, title string, data any) pageData {
	return pageData{Title: title, Context: v.Token, Viewer: v, Data: data, CSRF: r.Header.Get(modulekit.FrameSessionCSRFHeader)}
}

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request, v viewer) {
	d := s.page(r, v, "Telnyx setup", s.setupData(r.Context()))
	d.L = s.screen(r, v, pageSetup)
	s.render(w, http.StatusOK, "setup", d)
}

func (s *Server) numbersPage(w http.ResponseWriter, r *http.Request, v viewer) {
	s.render(w, http.StatusOK, "numbers", s.page(r, v, "Telnyx numbers", s.numbersData(r.Context())))
}

// settingView is one setting as the setup tab and its JSON show it. A secret shows
// only whether it's saved.
type settingView struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Value   string `json:"value"`
	Saved   bool   `json:"saved"`
	Default string `json:"default"`
	Help    string `json:"help"`
}

// settingHelp is the help text the setup tab shows beside each setting; the help
// guide's settings page says the same.
var settingHelp = map[string]string{
	"telnyx_api_key":         "The key the module sends texts and lists numbers with. It's kept sealed in the core and never shown again.",
	"messaging_profile_id":   "The Telnyx messaging profile your texting numbers are on. Every text goes out with it.",
	"webhook_public_key":     "The public key from the Telnyx portal. The module checks every webhook's signature with it.",
	"inbox_interval_seconds": "How often the module works its inbox. It also works the inbox right after each webhook comes in.",
	"retention_days":         "How long the module keeps webhooks and its copies of pictures clients send.",
}

type setupView struct {
	Settings    []settingView `json:"settings"`
	WebhookPath string        `json:"webhook_path"`
	WebhookHelp string        `json:"webhook_help"`
	WhereToEdit string        `json:"where_to_edit"`
	Problem     string        `json:"problem,omitempty"`
}

const webhookHelp = "In the Telnyx messaging profile, set the inbound webhook URL to your Togavsu web address followed by this path."

const whereToEdit = "An admin changes these settings in Admin, Modules, Telnyx texting, Settings."

func (s *Server) setupData(ctx context.Context) setupView {
	out := setupView{WebhookPath: HookPath, WebhookHelp: webhookHelp, WhereToEdit: whereToEdit, Settings: []settingView{}}
	values, err := s.loadSettingsMap(ctx)
	if err != nil {
		s.c.Log.Printf("texting-telnyx: setup settings: %v", err)
		out.Problem = "The settings can't be read from the core right now. Try again in a minute."
		values = map[string]string{}
	}
	m, err := modulekit.ParseManifest(mustManifest())
	if err != nil {
		out.Problem = "The module's manifest can't be read."
		return out
	}
	for _, spec := range m.Settings {
		value := values[spec.Key]
		view := settingView{Key: spec.Key, Label: spec.Label, Default: spec.Default, Help: settingHelp[spec.Key], Saved: value != ""}
		switch {
		case spec.Secret || spec.Key == "webhook_public_key":
			// Secrets never leave the core; the public key is long, so it shows as saved.
		default:
			view.Value = value
		}
		out.Settings = append(out.Settings, view)
	}
	return out
}

func mustManifest() []byte {
	raw, err := packageFS.ReadFile("package/togavsu-module.yaml")
	if err != nil {
		return nil
	}
	return raw
}

type numbersView struct {
	Numbers []Number `json:"numbers"`
	Problem string   `json:"problem,omitempty"`
}

// numbersData lists the profile's numbers, or says in plain words why it can't.
func (s *Server) numbersData(ctx context.Context) numbersView {
	numbers, err := s.ListNumbers(ctx)
	out := numbersView{Numbers: numbers}
	if out.Numbers == nil {
		out.Numbers = []Number{}
	}
	if err != nil {
		out.Problem = contractMessage(s.contractResult(nil, err))
	}
	return out
}
