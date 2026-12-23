package textingtelnyx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const setupAnswer = `{"page":"m.texting-telnyx.setup","panels":[{"id":"webhook","column":"main","order":0},{"id":"settings","column":"main","order":1}],"setups":[]}`

func panelIDs(sc screen, side bool) string {
	var out []string
	for _, p := range sc.Column(side) {
		out = append(out, p.ID)
	}
	return strings.Join(out, " ")
}

func layoutForm(h http.Handler, header string, f url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/layout/panel", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if header != "" {
		req.Header.Set(contextHeader, header)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The layout forms are for admins only, as the setup tab and its layout endpoints are:
// staff and attorneys are refused before anything reaches the core.
func TestLayoutFormsAreAdminOnly(t *testing.T) {
	core := newLayoutCore(t)
	h := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	tok := layoutFakeToken(t)
	f := url.Values{"context": {tok}, "page": {"setup"}, "panel": {"webhook"}, "op": {"hide"}, "back": {"/m/texting-telnyx/setup"}}
	for _, role := range []string{"staff", "attorney"} {
		core.mu.Lock()
		core.role = role
		core.mu.Unlock()
		if rec := layoutForm(h, "", f); rec.Code != http.StatusNotFound {
			t.Fatalf("%s layout form: %d", role, rec.Code)
		}
		if rec := layoutDo(h, "POST", "/api/layouts/setup/panels/webhook/hide", tok, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s layout endpoint: %d", role, rec.Code)
		}
	}
	if calls := core.take(); len(calls) != 0 {
		t.Fatalf("a non-admin's layout change reached the core: %v", calls)
	}
	core.mu.Lock()
	core.role = "admin"
	core.mu.Unlock()
	if rec := layoutForm(h, "", f); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/m/texting-telnyx/setup?") {
		t.Fatalf("admin layout form: %d", rec.Code)
	}
	if calls := core.take(); len(calls) != 1 || calls[0].Path != "/api/v1/modules/texting-telnyx/layout-pages/setup/panels/webhook/hide" || calls[0].Context != tok {
		t.Fatalf("admin change: %v", calls)
	}
}

// One viewer token per request. A layout form whose context isn't the token the guard
// verified (the header here) is refused; a page the manifest doesn't declare is not
// found. Neither reaches the core.
func TestLayoutFormUsesTheVerifiedToken(t *testing.T) {
	core := newLayoutCore(t)
	h := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	verified, other := layoutFakeToken(t), layoutFakeToken(t)
	f := url.Values{"context": {other}, "page": {"setup"}, "panel": {"webhook"}, "op": {"hide"}, "back": {"/m/texting-telnyx/setup"}}
	if rec := layoutForm(h, verified, f); rec.Code != http.StatusForbidden {
		t.Fatalf("a form for another context: %d", rec.Code)
	}
	f.Set("context", verified)
	f.Set("page", "nowhere")
	if rec := layoutForm(h, verified, f); rec.Code != http.StatusNotFound {
		t.Fatalf("undeclared page: %d", rec.Code)
	}
	if calls := core.take(); len(calls) != 0 {
		t.Fatalf("refused forms reached the core: %v", calls)
	}
	f.Set("page", "setup")
	if rec := layoutForm(h, verified, f); rec.Code != http.StatusSeeOther {
		t.Fatalf("the verified form: %d", rec.Code)
	}
	if calls := core.take(); len(calls) != 1 || calls[0].Context != verified {
		t.Fatal("the change didn't go through with the verified token")
	}
}

// A tab opened with the context header alone reads the admin's arrangement with that
// token and keeps the setup bar; with a header and a query that differ, the layout read
// uses the token the guard verified (the query).
func TestScreenUsesTheVerifiedToken(t *testing.T) {
	core := newLayoutCore(t)
	core.answerWith(http.StatusOK, setupAnswer)
	s := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}})
	tok, other := layoutFakeToken(t), layoutFakeToken(t)

	r := httptest.NewRequest("GET", "/setup?edit=1", nil)
	r.Header.Set(contextHeader, tok)
	v, err := s.viewer(r)
	if err != nil || v.Token != tok {
		t.Fatalf("header viewer: %v", err)
	}
	sc := s.screen(r, v, pageSetup)
	if !sc.live || sc.Bar() == "" || !strings.Contains(string(sc.Buttons("webhook")), `value="hide"`) {
		t.Fatal("a header-only tab lost its layout")
	}
	if calls := core.take(); len(calls) != 1 || calls[0].Context != tok {
		t.Fatal("the layout read didn't use the header token")
	}
	if !strings.Contains(sc.v.Back, "context="+tok) {
		t.Fatal("the layout forms' back address lost the verified token")
	}

	r = httptest.NewRequest("GET", "/setup?context="+tok, nil)
	r.Header.Set(contextHeader, other)
	if v, err = s.viewer(r); err != nil || v.Token != tok {
		t.Fatalf("query viewer: %v", err)
	}
	s.screen(r, v, pageSetup)
	if calls := core.take(); len(calls) != 1 || calls[0].Context != tok {
		t.Fatal("the layout read used a token the guard didn't verify")
	}
}

// A core that takes the layout read and never answers can't hold the tab open: past
// layoutWait it draws in the manifest's order with no setup bar.
func TestScreenFallsBackWhenTheCoreStalls(t *testing.T) {
	stop := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(stop); stalled.Close() })
	s := New(Config{Core: stalled.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}})
	r := httptest.NewRequest("GET", "/setup?edit=1", nil)
	start := time.Now()
	sc := s.screen(r, viewer{Token: layoutFakeToken(t)}, pageSetup)
	if took := time.Since(start); took > layoutWait+2*time.Second {
		t.Fatalf("the tab waited %s for a stalled core", took)
	}
	if sc.live || sc.Bar() != "" || sc.Buttons("webhook") != "" || panelIDs(sc, false) != "webhook settings" {
		t.Fatalf("fallback: live %v, main %q", sc.live, panelIDs(sc, false))
	}
	if r.Context().Err() != nil {
		t.Fatal("the layout wait ended the tab's request")
	}
}

// A core that answers with no panels, or none the manifest declares, can't leave the tab
// blank: it draws in the manifest's order with no setup bar.
func TestScreenFallsBackOnAnEmptyArrangement(t *testing.T) {
	for _, answer := range []string{
		`{"page":"m.texting-telnyx.setup","panels":[],"setups":[]}`,
		`{"page":"m.texting-telnyx.setup","panels":[{"id":"elsewhere","column":"main"}],"setups":[]}`,
		`{}`,
	} {
		core := newLayoutCore(t)
		core.answerWith(http.StatusOK, answer)
		s := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}})
		tok := layoutFakeToken(t)
		sc := s.screen(httptest.NewRequest("GET", "/setup?edit=1&context="+tok, nil), viewer{Token: tok}, pageSetup)
		if sc.live || sc.Bar() != "" || panelIDs(sc, false) != "webhook settings" {
			t.Fatalf("answer %s: live %v, main %q", answer, sc.live, panelIDs(sc, false))
		}
	}
}

// With every main panel hidden, a side panel still draws in the side column.
func TestSidePanelsStayInTheSideColumn(t *testing.T) {
	core := newLayoutCore(t)
	core.answerWith(http.StatusOK, `{"page":"m.texting-telnyx.setup","panels":[{"id":"webhook","column":"main","hidden":true},{"id":"settings","column":"side","side":true}],"setups":[]}`)
	s := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}})
	tok := layoutFakeToken(t)
	sc := s.screen(httptest.NewRequest("GET", "/setup?context="+tok, nil), viewer{Token: tok}, pageSetup)
	if panelIDs(sc, false) != "" || panelIDs(sc, true) != "settings" || len(sc.Sides()) != 2 {
		t.Fatalf("columns: main %q side %q", panelIDs(sc, false), panelIDs(sc, true))
	}
}

// A context check the core couldn't answer is "can't reach the core" (502), not a
// refusal of the token; only a real refusal is 401.
func TestLayoutContextCheckFailures(t *testing.T) {
	core := newLayoutCore(t)
	h := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	tok := layoutFakeToken(t)
	for _, c := range []struct {
		verify, want int
		code         string
	}{
		{http.StatusInternalServerError, http.StatusBadGateway, "core_unavailable"},
		{http.StatusServiceUnavailable, http.StatusBadGateway, "core_unavailable"},
		{http.StatusUnauthorized, http.StatusUnauthorized, "unauthenticated"},
	} {
		core.mu.Lock()
		core.verifyStatus = c.verify
		core.mu.Unlock()
		rec := layoutDo(h, "GET", "/api/layouts/setup", tok, "")
		if rec.Code != c.want || !strings.Contains(rec.Body.String(), `"`+c.code+`"`) {
			t.Fatalf("check answered %d: %d %s", c.verify, rec.Code, rec.Body)
		}
	}
	down := New(Config{Core: "http://127.0.0.1:1", Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	if rec := layoutDo(down, "GET", "/api/layouts/setup", tok, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("core unreachable: %d %s", rec.Code, rec.Body)
	}
	if calls := core.take(); len(calls) != 0 {
		t.Fatalf("an unverified request reached the layout API: %v", calls)
	}
}

// A change carries the caller's Idempotency-Key on to the core; one without a key
// carries none.
func TestLayoutIdempotencyKeyPassesThrough(t *testing.T) {
	core := newLayoutCore(t)
	h := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	tok, key := layoutFakeToken(t), layoutFakeToken(t)
	req := httptest.NewRequest("POST", "/api/layouts/setup/setups", strings.NewReader(`{"name":"Mornings"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(contextHeader, tok)
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d", rec.Code)
	}
	if calls := core.take(); len(calls) != 1 || calls[0].Idem != key || calls[0].Context != tok {
		t.Fatal("the core didn't get the caller's key and token")
	}
	if rec := layoutDo(h, "POST", "/api/layouts/setup/reset", tok, ""); rec.Code != http.StatusOK {
		t.Fatalf("reset: %d", rec.Code)
	}
	if calls := core.take(); len(calls) != 1 || calls[0].Idem != "" {
		t.Fatal("a key reached the core that the caller didn't send")
	}
}

// Each layout operation is one the core lists as a module tool: an operationId, the
// context token header as its only security, every path value declared and required,
// no required that isn't true or false, a JSON body on a change, the Idempotency-Key
// header, and paths relative to the module (the core's dispatcher adds the prefix).
func TestLayoutOpenAPIIsAToolList(t *testing.T) {
	core := newLayoutCore(t)
	h := New(Config{Core: core.URL, Token: layoutFakeToken(t), HTTP: &http.Client{Transport: loopbackOnly{}}}).Handler()
	var doc struct {
		Servers    []map[string]any                     `json:"servers"`
		Paths      map[string]map[string]map[string]any `json:"paths"`
		Components map[string]map[string]map[string]any `json:"components"`
	}
	rec := layoutDo(h, "GET", "/api/openapi.json", layoutFakeToken(t), "")
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Servers) != 1 || doc.Servers[0]["url"] != Prefix {
		t.Fatalf("servers: %v", doc.Servers)
	}
	if ct := doc.Components["securitySchemes"]["contextToken"]; ct["type"] != "apiKey" || ct["in"] != "header" || ct["name"] != contextHeader {
		t.Fatalf("context scheme: %v", ct)
	}
	ops, ids := 0, map[string]bool{}
	for path, item := range doc.Paths {
		if strings.HasPrefix(path, Prefix) || !strings.HasPrefix(path, "/api/") {
			t.Errorf("path %s isn't relative to the module", path)
		}
		for method, op := range item {
			declared := map[string]bool{}
			idem := false
			params, _ := op["parameters"].([]any)
			for _, raw := range params {
				p, _ := raw.(map[string]any)
				if _, isBool := p["required"].(bool); !isBool {
					t.Errorf("%s %s: parameter %v required is %v", method, path, p["name"], p["required"])
				}
				switch p["in"] {
				case "path":
					if p["required"] != true {
						t.Errorf("%s %s: path %v not required", method, path, p["name"])
					}
					declared[p["name"].(string)] = true
				case "header":
					idem = idem || p["name"] == "Idempotency-Key"
				}
			}
			for _, seg := range strings.Split(path, "/") {
				if strings.HasPrefix(seg, "{") && !declared[strings.Trim(seg, "{}")] {
					t.Errorf("%s %s: path value %s undeclared", method, path, seg)
				}
			}
			if !strings.HasPrefix(path, "/api/layouts/") {
				continue
			}
			ops++
			id, _ := op["operationId"].(string)
			if id == "" || ids[id] {
				t.Errorf("%s %s: operationId %q", method, path, id)
			}
			ids[id] = true
			sec, _ := op["security"].([]any)
			if len(sec) != 1 {
				t.Errorf("%s %s: security %v", method, path, op["security"])
			} else if req, _ := sec[0].(map[string]any); len(req) != 1 || req["contextToken"] == nil {
				t.Errorf("%s %s: security %v", method, path, op["security"])
			}
			if method != "get" && !idem {
				t.Errorf("%s %s: no Idempotency-Key header", method, path)
			}
			if method == "post" {
				body, _ := op["requestBody"].(map[string]any)
				content, _ := body["content"].(map[string]any)
				js, _ := content["application/json"].(map[string]any)
				if schema, _ := js["schema"].(map[string]any); schema["type"] != "object" {
					t.Errorf("%s %s: body %v", method, path, op["requestBody"])
				}
			}
		}
	}
	if ops != 10 {
		t.Fatalf("layout operations: %d", ops)
	}
}
