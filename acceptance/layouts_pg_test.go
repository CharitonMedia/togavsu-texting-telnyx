package acceptance

import (
	"encoding/json"
	"html"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
)

var (
	panelAttr = regexp.MustCompile(`data-panel="([a-z-]+)"`)
	backField = regexp.MustCompile(`name="back" value="(/m/texting-telnyx/[^"]*)"`)
	csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
)

// drawnPanels is a screen's panel order: the main column, "|", the side column.
func drawnPanels(body string) string {
	main, side, _ := strings.Cut(body, `class="matter-side"`)
	ids := func(s string) string {
		var out []string
		for _, m := range panelAttr.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, " ")
	}
	return ids(main) + "|" + ids(side)
}

// The setup tab is a layout page: listed for agents, drawn in the manifest's order with
// the setup bar, rearranged through its Customize forms (an admin's alone), readable
// through the layout API, and the same when opened with the context header alone. The
// fallback when the core can't answer is in layouts_test.go.
func TestSetupTabArranges(t *testing.T) {
	k := installed(t, "")
	page := modulekit.LayoutPageID(textingtelnyx.ID, "setup")
	if r := k.quiet(k.Admin.Do(http.MethodGet, "/api/v1/layout-pages?limit=200", nil), http.StatusOK); !strings.Contains(r.Body, `"id":"`+page+`"`) {
		t.Fatal("setup page is not listed")
	}
	tok := k.ContextFor("admin", textingtelnyx.ID, "")
	open := func(query string) string {
		t.Helper()
		return k.quiet(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/setup?context="+url.QueryEscape(tok)+query, nil), http.StatusOK).Body
	}
	body := open("")
	if got := drawnPanels(body); got != "webhook settings|" || !strings.Contains(body, `class="page-setups"`) || !strings.Contains(body, "Showing Standard layout") {
		t.Fatalf("standard setup tab: %q, setup bar %v, standard named %v", got, strings.Contains(body, `class="page-setups"`), strings.Contains(body, "Showing Standard layout"))
	}
	body = open("&edit=1")
	if !strings.Contains(body, `aria-label="Hide: Inbound webhook"`) {
		t.Fatalf("customize buttons missing: panels %q, missing control %q", drawnPanels(body), "Hide: Inbound webhook")
	}
	post := func(form url.Values) {
		t.Helper()
		back, csrf := backField.FindStringSubmatch(body), csrfField.FindStringSubmatch(body)
		if back == nil || csrf == nil {
			t.Fatalf("panels %q: back field %v, csrf field %v", drawnPanels(body), back != nil, csrf != nil)
		}
		form.Set("context", tok)
		form.Set("page", "setup")
		form.Set("edit", "1")
		form.Set("back", html.UnescapeString(back[1]))
		form.Set("csrf", html.UnescapeString(csrf[1]))
		r := k.Admin.Raw(http.MethodPost, textingtelnyx.Prefix+"/layout/panel", []byte(form.Encode()),
			"Content-Type", "application/x-www-form-urlencoded", "X-CSRF-Token", html.UnescapeString(csrf[1]))
		if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, textingtelnyx.Prefix+"/setup?") {
			t.Fatalf("layout form: %d, back to %s", r.Code, sansQuery(r.Loc))
		}
	}
	post(url.Values{"panel": {"settings"}, "op": {"up"}, "past": {"webhook"}})
	post(url.Values{"panel": {"webhook"}, "op": {"side"}})
	if got := drawnPanels(open("")); got != "settings|webhook" {
		t.Fatalf("after moves: %q", got)
	}
	post(url.Values{"panel": {"webhook"}, "op": {"hide"}})
	if got := drawnPanels(open("")); got != "settings|" {
		t.Fatalf("after hide: %q", got)
	}
	if r := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/me/layout?page="+page, nil); !strings.Contains(r.Body, `"widget_id":"webhook"`) || !strings.Contains(r.Body, `"hidden":true`) {
		t.Fatalf("agent read: webhook listed %v, hidden %v", strings.Contains(r.Body, `"widget_id":"webhook"`), strings.Contains(r.Body, `"hidden":true`))
	}
	// Agents do the same through the module's layout endpoints, as the admin the context
	// token names (the manifest's layouts:read and layouts:write).
	api := textingtelnyx.Prefix + "/api/layouts/setup"
	if r := k.quiet(k.Admin.Do(http.MethodGet, api+"?context="+url.QueryEscape(tok), nil), http.StatusOK); !strings.Contains(r.Body, `"page":"`+page+`"`) || !strings.Contains(r.Body, `"hidden":true`) {
		t.Fatalf("agent endpoint read: page %v, hidden %v", strings.Contains(r.Body, `"page":"`+page+`"`), strings.Contains(r.Body, `"hidden":true`))
	}
	csrf := html.UnescapeString(csrfField.FindStringSubmatch(body)[1])
	if r := k.Admin.Raw(http.MethodPost, api+"/panels/webhook/show?context="+url.QueryEscape(tok), []byte(`{}`), "Content-Type", "application/json", "X-CSRF-Token", csrf); r.Code != http.StatusOK || !strings.Contains(r.Body, `"panels"`) {
		t.Fatalf("agent endpoint show: %d, panels listed %v", r.Code, strings.Contains(r.Body, `"panels"`))
	}
	if got := drawnPanels(open("")); got != "settings|webhook" {
		t.Fatalf("after agent show: %q", got)
	}
	k.quiet(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/api/layouts/nowhere?context="+url.QueryEscape(tok), nil), http.StatusNotFound)

	// With the context header alone (no context in the address) the tab reads the same
	// arrangement, with the setup bar.
	r := k.quiet(k.Admin.Raw(http.MethodGet, textingtelnyx.Prefix+"/setup?edit=1", nil, "X-Togavsu-Context-Token", tok), http.StatusOK)
	if got := drawnPanels(r.Body); got != "settings|webhook" || !strings.Contains(r.Body, "page-setups") || !strings.Contains(r.Body, "Messaging profile id") {
		t.Fatalf("header-only tab: %q", got)
	}

	// Staff and attorneys can't change the admin tab's layout through its forms either.
	for _, role := range []string{"staff", "attorney"} {
		other := k.ContextFor(role, textingtelnyx.ID, "")
		form := url.Values{"context": {other}, "page": {"setup"}, "panel": {"settings"}, "op": {"hide"}, "back": {textingtelnyx.Prefix + "/setup"}}
		// A client with no session, as an agent posts, so only the module's own check stands.
		if r := k.NewClient().Raw(http.MethodPost, textingtelnyx.Prefix+"/layout/panel", []byte(form.Encode()),
			"Content-Type", "application/x-www-form-urlencoded", "X-Togavsu-Context-Token", other); r.Code != http.StatusNotFound {
			t.Fatalf("%s layout form: %d", role, r.Code)
		}
	}
	// The same post as the admin goes through, so the refusals above are the module's.
	form := url.Values{"context": {tok}, "page": {"setup"}, "panel": {"settings"}, "op": {"show"}, "back": {textingtelnyx.Prefix + "/setup"}}
	if r := k.NewClient().Raw(http.MethodPost, textingtelnyx.Prefix+"/layout/panel", []byte(form.Encode()),
		"Content-Type", "application/x-www-form-urlencoded", "X-Togavsu-Context-Token", tok); r.Code != http.StatusSeeOther {
		t.Fatalf("admin layout form without a session: %d", r.Code)
	}
	if got := drawnPanels(open("")); got != "settings|webhook" {
		t.Fatalf("after refused forms: %q", got)
	}
}

type arrangement struct {
	Page   string `json:"page"`
	Panels []struct {
		ID     string `json:"id"`
		Column string `json:"column"`
		Hidden bool   `json:"hidden"`
	} `json:"panels"`
	Setups []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Default bool   `json:"default"`
	} `json:"setups"`
	Current    string `json:"current"`
	SetupLimit int    `json:"setup_limit"`
}

// order is the arrangement's panels: shown ones by column, hidden ones marked.
func (a arrangement) order() string {
	var out []string
	for _, p := range a.Panels {
		s := p.ID + ":" + p.Column
		if p.Hidden {
			s += ":hidden"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// An agent with a bearer token gets an admin's context token from the core and arranges
// the setup tab through this module's layout endpoints: a named setup made the default,
// Reset back to exactly that setup and to the standard layout, a duplicate name and a
// full page refused with 409, and a starting layout for a role that a new person of
// that role starts from.
func TestAgentArrangesTheSetupTab(t *testing.T) {
	k := installed(t, "")
	page := modulekit.LayoutPageID(textingtelnyx.ID, "setup")
	agent := k.AgentToken("admin", "modules:read")
	tok, _ := agent.Must(http.StatusCreated, http.MethodPost, "/api/v1/modules/"+textingtelnyx.ID+"/context-tokens", map[string]any{}).JSON["token"].(string)
	if tok == "" {
		t.Fatal("the agent got no context token")
	}
	api := textingtelnyx.Prefix + "/api/layouts/setup"
	call := func(method, path string, body any, want int) arrangement {
		t.Helper()
		r := agent.Do(method, api+path, body, "X-Togavsu-Context-Token", tok)
		if r.Code != want {
			t.Fatalf("%s %s: %d, code %q", method, path, r.Code, errCode(r.Body))
		}
		var a arrangement
		if want == http.StatusOK {
			if err := json.Unmarshal([]byte(r.Body), &a); err != nil {
				t.Fatalf("%s %s: not JSON", method, path)
			}
		}
		return a
	}
	standard := call(http.MethodGet, "", nil, http.StatusOK)
	if standard.Page != page || standard.order() != "webhook:main settings:main" {
		t.Fatalf("standard: %s %q", standard.Page, standard.order())
	}

	// A named setup made the default.
	call(http.MethodPost, "/panels/webhook/side", map[string]any{}, http.StatusOK)
	call(http.MethodPost, "/panels/settings/up", map[string]any{}, http.StatusOK)
	saved := call(http.MethodPost, "/setups", map[string]any{"name": "Keys first", "default": true}, http.StatusOK)
	var mine string
	for _, st := range saved.Setups {
		if st.Name == "Keys first" && st.Default {
			mine = st.ID
		}
	}
	if mine == "" || saved.Current != "Keys first" {
		t.Fatalf("saved setups: %+v current %q", saved.Setups, saved.Current)
	}
	want := saved.order()
	// The same name again is a 409 conflict, in this module's error shape.
	if r := agent.Do(http.MethodPost, api+"/setups", map[string]any{"name": "Keys first"}, "X-Togavsu-Context-Token", tok); r.Code != http.StatusConflict || !strings.Contains(r.Body, `"code":"conflict"`) {
		t.Fatalf("duplicate name: %d, code %q", r.Code, errCode(r.Body))
	}

	// Reset to the standard layout, then Reset with no choice opens exactly the default.
	if got := call(http.MethodPost, "/reset", map[string]any{"setup_id": string(modulekit.LayoutStandard)}, http.StatusOK).order(); got != standard.order() {
		t.Fatalf("reset to standard: %q", got)
	}
	call(http.MethodPost, "/panels/webhook/hide", map[string]any{}, http.StatusOK)
	if got := call(http.MethodPost, "/reset", map[string]any{}, http.StatusOK); got.order() != want || got.Current != "Keys first" {
		t.Fatalf("reset to the default: %q %q, want %q", got.order(), got.Current, want)
	}

	// Fill the page's setups up to the limit; one more is a 409 layout_limit.
	full := call(http.MethodGet, "", nil, http.StatusOK)
	for i := len(full.Setups); i < full.SetupLimit; i++ {
		call(http.MethodPost, "/setups", map[string]any{"name": "Extra " + strconv.Itoa(i)}, http.StatusOK)
	}
	if r := agent.Do(http.MethodPost, api+"/setups", map[string]any{"name": "One too many"}, "X-Togavsu-Context-Token", tok); r.Code != http.StatusConflict || !strings.Contains(r.Body, `"code":"layout_limit"`) {
		t.Fatalf("past the limit: %d, code %q", r.Code, errCode(r.Body))
	}

	// The admin's arrangement becomes the attorney role's starting layout: the attorney,
	// who never arranged the tab, starts from it.
	call(http.MethodPost, "/reset", map[string]any{"setup_id": mine}, http.StatusOK)
	call(http.MethodPost, "/role-layout", map[string]any{"role": "attorney"}, http.StatusOK)
	r := k.Attorney.Must(http.StatusOK, http.MethodGet, "/api/v1/me/layout?page="+page, nil)
	var working struct {
		Widgets []struct {
			ID     string `json:"widget_id"`
			Hidden bool   `json:"hidden"`
			X      int    `json:"x"`
			Y      int    `json:"y"`
		} `json:"widgets"`
	}
	if err := json.Unmarshal([]byte(r.Body), &working); err != nil || len(working.Widgets) != 2 {
		t.Fatalf("attorney layout: %d widgets", len(working.Widgets))
	}
	first := working.Widgets[0]
	for _, w := range working.Widgets {
		if w.Y < first.Y || (w.Y == first.Y && w.X < first.X) {
			first = w
		}
	}
	if first.ID != "settings" {
		t.Fatalf("the attorney doesn't start from the role layout: first panel %s", first.ID)
	}
}

// quiet is want without the answer's body in the failure message: pages and answers can
// hold context tokens and CSRF values.
func (k *kit) quiet(r coretest.Resp, code int) coretest.Resp {
	k.t.Helper()
	if r.Code != code {
		k.t.Fatalf("status %d, want %d", r.Code, code)
	}
	return r
}

// sansQuery is a path with its query (and the context token in it) left out.
func sansQuery(p string) string {
	path, _, _ := strings.Cut(p, "?")
	return path
}

// errCode is the code of an error answer in this module's error shape, or "".
func errCode(body string) string {
	var e struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &e) != nil {
		return ""
	}
	if e.Code != "" {
		return e.Code
	}
	return e.Error.Code
}

// The setup tab links the core stylesheet and follows the device's mode: its root says
// data-mode="device", so the core's cards, notices, Customize hint and buttons sit on
// colors the module's text reads well on, in light and dark mode alike. The colors come
// from the real core's stylesheet and the module's.
func TestSetupTabReadableInBothModes(t *testing.T) {
	k := installed(t, "")
	tok := k.ContextFor("admin", textingtelnyx.ID, "")
	body := k.quiet(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/setup?edit=1&context="+url.QueryEscape(tok), nil), http.StatusOK).Body
	if !strings.Contains(body, `<html lang="en" data-mode="device">`) || !strings.Contains(body, modulekit.CoreStylesheet) {
		t.Fatalf("setup tab root: device mode %v, core stylesheet %v", strings.Contains(body, `data-mode="device"`), strings.Contains(body, modulekit.CoreStylesheet))
	}
	for _, class := range []string{`class="card panel"`, `class="customize-hint"`, `class="page-setups"`} {
		if !strings.Contains(body, class) {
			t.Fatalf("setup tab in Customize has no %s", class)
		}
	}
	coreCSS := k.quiet(k.Admin.Do(http.MethodGet, modulekit.CoreStylesheet, nil), http.StatusOK).Body
	modCSS := k.quiet(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/static/style.css?context="+url.QueryEscape(tok), nil), http.StatusOK).Body
	find := func(css, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("stylesheet has no match for %s", pattern)
		}
		return m[1]
	}
	const hex = `(#[0-9a-fA-F]{6}|#[0-9a-fA-F]{3})\b`
	// Core cards and buttons set no text color of their own, so the module's text color is
	// what shows on them.
	if card := find(coreCSS, `(\.card\{[^}]*\})`); strings.Contains(card, ";color:") || strings.Contains(card, "{color:") {
		t.Fatalf("the core's card sets its text color: %s", card)
	}
	light := map[string]string{
		"card":           find(coreCSS, `:root\{[^}]*--surface:`+hex),
		"notice":         find(coreCSS, `\.notice\{background:`+hex),
		"customize hint": find(coreCSS, `\.customize-hint\{background:`+hex),
	}
	dark := map[string]string{
		"card":           find(coreCSS, `:root\[data-mode=device\]\{--surface:`+hex),
		"notice":         find(modCSS, `:root\[data-mode=device\] \.notice \{ background: `+hex),
		"customize hint": find(modCSS, `:root\[data-mode=device\] \.customize-hint \{ background: `+hex),
	}
	lightText := find(modCSS, `^:root \{ --fg: `+hex)
	darkText := find(modCSS, `prefers-color-scheme: dark\) \{ :root \{ --fg: `+hex)
	for mode, set := range map[string]map[string]string{"light": light, "dark": dark} {
		text := lightText
		if mode == "dark" {
			text = darkText
		}
		for what, bg := range set {
			if c := contrast(text, bg); c < 4.5 {
				t.Fatalf("%s mode %s: text %s on %s is %.2f:1", mode, what, text, bg, c)
			}
		}
	}
}

// contrast is the WCAG contrast ratio of two #rgb or #rrggbb colors.
func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(hex string) float64 {
	digits := strings.TrimPrefix(hex, "#")
	if len(digits) == 3 {
		digits = string([]byte{digits[0], digits[0], digits[1], digits[1], digits[2], digits[2]})
	}
	v, _ := strconv.ParseUint(digits, 16, 32)
	ch := func(shift uint) float64 {
		c := float64((v>>shift)&0xff) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(16) + 0.7152*ch(8) + 0.0722*ch(0)
}
