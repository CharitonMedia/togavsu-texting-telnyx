package acceptance

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"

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
// the setup bar, rearranged through its Customize forms, readable through the layout
// API, and drawn in the standard order with no setup bar when the core can't answer.
func TestSetupTabArranges(t *testing.T) {
	k := installed(t, "")
	page := modulekit.LayoutPageID(textingtelnyx.ID, "setup")
	if r := k.want(k.Admin.Do(http.MethodGet, "/api/v1/layout-pages?limit=200", nil), http.StatusOK); !strings.Contains(r.Body, `"id":"`+page+`"`) {
		t.Fatalf("setup page is not listed: %s", r.Body)
	}
	tok := k.ContextFor("admin", textingtelnyx.ID, "")
	open := func(query string) string {
		t.Helper()
		return k.want(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/setup?context="+url.QueryEscape(tok)+query, nil), http.StatusOK).Body
	}
	body := open("")
	if got := drawnPanels(body); got != "webhook settings|" || !strings.Contains(body, `class="page-setups"`) || !strings.Contains(body, "Showing Standard layout") {
		t.Fatalf("standard setup tab: %q %s", got, body)
	}
	body = open("&edit=1")
	if !strings.Contains(body, `aria-label="Hide: Inbound webhook"`) {
		t.Fatalf("customize buttons missing: %s", body)
	}
	post := func(form url.Values) {
		t.Helper()
		back, csrf := backField.FindStringSubmatch(body), csrfField.FindStringSubmatch(body)
		if back == nil || csrf == nil {
			t.Fatalf("no back or csrf field: %s", body)
		}
		form.Set("context", tok)
		form.Set("page", "setup")
		form.Set("edit", "1")
		form.Set("back", html.UnescapeString(back[1]))
		form.Set("csrf", html.UnescapeString(csrf[1]))
		r := k.Admin.Raw(http.MethodPost, textingtelnyx.Prefix+"/layout/panel", []byte(form.Encode()),
			"Content-Type", "application/x-www-form-urlencoded", "X-CSRF-Token", html.UnescapeString(csrf[1]))
		if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, textingtelnyx.Prefix+"/setup?") {
			t.Fatalf("layout form: %d %s %s", r.Code, r.Loc, r.Body)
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
		t.Fatalf("agent read: %s", r.Body)
	}
	// Agents do the same through the module's layout endpoints, as the admin the context
	// token names (the manifest's layouts:read and layouts:write).
	api := textingtelnyx.Prefix + "/api/layouts/setup"
	if r := k.want(k.Admin.Do(http.MethodGet, api+"?context="+url.QueryEscape(tok), nil), http.StatusOK); !strings.Contains(r.Body, `"page":"`+page+`"`) || !strings.Contains(r.Body, `"hidden":true`) {
		t.Fatalf("agent endpoint read: %s", r.Body)
	}
	csrf := html.UnescapeString(csrfField.FindStringSubmatch(body)[1])
	if r := k.Admin.Raw(http.MethodPost, api+"/panels/webhook/show?context="+url.QueryEscape(tok), []byte(`{}`), "Content-Type", "application/json", "X-CSRF-Token", csrf); r.Code != http.StatusOK || !strings.Contains(r.Body, `"panels"`) {
		t.Fatalf("agent endpoint show: %d %s", r.Code, r.Body)
	}
	if got := drawnPanels(open("")); got != "settings|webhook" {
		t.Fatalf("after agent show: %q", got)
	}
	k.want(k.Admin.Do(http.MethodGet, textingtelnyx.Prefix+"/api/layouts/nowhere?context="+url.QueryEscape(tok), nil), http.StatusNotFound)

	// With no context token in the address the core can't be asked: the standard order,
	// no setup bar, and the tab still shows its settings.
	r := k.want(k.Admin.Raw(http.MethodGet, textingtelnyx.Prefix+"/setup?edit=1", nil, "X-Togavsu-Context-Token", tok), http.StatusOK)
	if got := drawnPanels(r.Body); got != "webhook settings|" || strings.Contains(r.Body, "page-setups") || strings.Contains(r.Body, "panel-ops") || !strings.Contains(r.Body, "Messaging profile id") {
		t.Fatalf("fallback: %q %s", got, r.Body)
	}
}
