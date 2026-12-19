package textingtelnyx

import (
	"context"
	"html/template"
	"net/http"
	"sync"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Screen layouts (core PRD 8.6). The Telnyx setup tab is a layout page in the manifest
// (layout_pages); the core keeps each person's arrangement of it and their saved setups,
// and the tab draws its panels in that order with the setup bar and Customize buttons
// (pages/setup.html "grid"). A layout never changes what a person may see. Agents read
// and write the same arrangement through this module's /m/texting-telnyx/api/layouts/{page}
// endpoints (layoutapi.go) or the core's /api/v1/me/layout?page=m.texting-telnyx.setup.
// The manifest declares layouts:read and layouts:write; the core needs both to answer
// the arrangement.
//
// When the core can't answer (an older core, a lost connection, or no answer within
// layoutWait), the screen draws its panels in the manifest's order with no setup bar.
//
// One viewer token per request: the tab, its layout read and the layout forms all use
// the admin token the guard verified (the context query, else the header). A form that
// posts another context is refused, and like the tab, the forms are for admins only.

// pageSetup is the Telnyx setup tab's layout page id, as package/togavsu-module.yaml
// declares it.
const pageSetup = "setup"

// layoutAction is the frame address the layout forms post to; the route is
// POST /layout/{action}.
const layoutAction = Prefix + "/layout"

func (s *Server) layoutClient() modulekit.LayoutClient {
	return modulekit.LayoutClient{Core: s.c.Core, Token: s.c.Token, Module: ID, HTTP: s.c.HTTP}
}

// layoutForms takes the setup bar's and Customize buttons' forms. They are for admins
// only, as the setup tab and its layout endpoints are; a form whose context isn't the
// token the guard verified is refused. The kit then makes the change through the core
// as that admin.
func (s *Server) layoutForms(w http.ResponseWriter, r *http.Request) {
	s.guard(true, func(w http.ResponseWriter, r *http.Request, v viewer) {
		if !declaredPage(r.PostFormValue("page")) {
			s.fail(w, r, notFound())
			return
		}
		if r.PostFormValue("context") != v.Token {
			s.fail(w, r, &inputError{Status: http.StatusForbidden, Code: "forbidden", Msg: "This form is for someone else. Reload the page and try again."})
			return
		}
		modulekit.LayoutFormHandler(s.layoutClient()).ServeHTTP(w, r)
	})(w, r)
}

// screen is one screen's panels as the viewer arranged them.
type screen struct {
	Page string
	v    modulekit.LayoutView
	live bool
}

// screen reads the viewer's arrangement of page. skip names panels this request has
// nothing to draw in; they leave the view, so the Customize buttons move past only
// panels the person can see.
func (s *Server) screen(r *http.Request, v viewer, page string, skip ...string) screen {
	lr, cancel := layoutRequest(r, v)
	lv, err := modulekit.LayoutViewFor(lr, s.layoutClient(), page, layoutAction)
	cancel()
	// An answer that names none of the page's panels (an older or mismatched core) would
	// leave the tab blank; it gets the manifest's order, as a failed read does.
	live := err == nil && namesDeclaredPanel(lv.Arrangement, page)
	if !live {
		lv = modulekit.LayoutView{Page: page, Arrangement: declaredArrangement(page)}
	}
	if len(skip) > zero {
		drop := map[string]bool{}
		for _, id := range skip {
			drop[id] = true
		}
		var keep []modulekit.LayoutPanel
		for _, p := range lv.Arrangement.Panels {
			if !drop[p.ID] {
				keep = append(keep, p)
			}
		}
		lv.Arrangement.Panels = keep
	}
	return screen{Page: page, v: lv, live: live}
}

// layoutRequest is r as the kit reads it for the layout: the verified viewer token in
// the context query (a tab opened with the header alone has none there), and a context
// that gives up after layoutWait. Only the layout read uses it.
func layoutRequest(r *http.Request, v viewer) (*http.Request, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(r.Context(), layoutWait)
	lr := r.Clone(ctx)
	q := lr.URL.Query()
	q.Set(modulekit.ContextParam, v.Token)
	lr.URL.RawQuery = q.Encode()
	return lr, cancel
}

// Bar is the setup bar, or nothing when the core couldn't answer.
func (sc screen) Bar() template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.Bar()
}

// HasSide reports a shown panel in the side column.
func (sc screen) HasSide() bool { return len(sc.v.Column("", true)) > zero }

// Sides lists the columns to draw: main, and side when it has a shown panel.
func (sc screen) Sides() []bool {
	if sc.HasSide() {
		return []bool{false, true}
	}
	return []bool{false}
}

// Column lists a column's shown panels in the viewer's order.
func (sc screen) Column(side bool) []modulekit.LayoutPanel { return sc.v.Column("", side) }

// Buttons are a panel's Customize buttons.
func (sc screen) Buttons(id string) template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.Buttons(id)
}

// HiddenPanels is the Customize list of hidden panels.
func (sc screen) HiddenPanels() template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.HiddenPanels("")
}

var (
	declaredOnce  sync.Once
	declaredPages map[string]modulekit.LayoutPage
)

// declaredPage reports whether the manifest declares page under layout_pages.
func declaredPage(page string) bool {
	declaredArrangement(page)
	_, ok := declaredPages[page]
	return ok
}

// declaredArrangement is page's panels as the manifest declares them: the standard
// layout, with no saved setups.
// namesDeclaredPanel says whether the core's arrangement holds at least one panel the
// manifest declares for page.
func namesDeclaredPanel(a modulekit.LayoutArrangement, page string) bool {
	declared := map[string]bool{}
	for _, p := range declaredArrangement(page).Panels {
		declared[p.ID] = true
	}
	for _, p := range a.Panels {
		if declared[p.ID] {
			return true
		}
	}
	return false
}

func declaredArrangement(page string) modulekit.LayoutArrangement {
	declaredOnce.Do(func() {
		declaredPages = map[string]modulekit.LayoutPage{}
		raw, err := packageFS.ReadFile("package/togavsu-module.yaml")
		if err != nil {
			return
		}
		m, err := modulekit.ParseManifest(raw)
		if err != nil {
			return
		}
		for _, p := range m.LayoutPages {
			declaredPages[p.ID] = p
		}
	})
	p := declaredPages[page]
	a := modulekit.LayoutArrangement{Page: modulekit.LayoutPageID(ID, page), Title: p.Title}
	for _, side := range []bool{false, true} {
		order := zero
		for _, d := range p.Panels {
			if d.Side != side {
				continue
			}
			col := "main"
			if side {
				col = "side"
			}
			a.Panels = append(a.Panels, modulekit.LayoutPanel{ID: d.ID, Title: d.Title, Tab: d.Tab, Column: col, Side: side, Hidden: d.Hidden, Order: order})
			order++
		}
	}
	return a
}
