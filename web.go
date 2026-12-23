package textingtelnyx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"strconv"
	"strings"
)

// viewer is the person (or agent) the core's context token names.
type viewer struct {
	UserID   string
	Roles    []string
	MatterID string
	Token    string
}

func (v viewer) has(roles ...string) bool {
	for _, have := range v.Roles {
		for _, want := range roles {
			if have == want {
				return true
			}
		}
	}
	return false
}

func (v viewer) firm() bool  { return v.has("admin", "attorney", "staff") }
func (v viewer) admin() bool { return v.has("admin") }

// IsAdmin is admin() for page templates.
func (v viewer) IsAdmin() bool { return v.admin() }

func contextToken(r *http.Request) string {
	if t := r.URL.Query().Get("context"); t != "" {
		return t
	}
	if t := r.Header.Get(contextHeader); t != "" {
		return t
	}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data") {
		if err := parseForm(r); err == nil {
			return r.FormValue("context")
		}
	}
	return ""
}

func parseForm(r *http.Request) error {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if r.MultipartForm != nil {
			return nil
		}
		return r.ParseMultipartForm(int64(maxBodyBytes))
	}
	return r.ParseForm()
}

var errNoViewer = errors.New("sign in through Togavsu")

func (s *Server) viewer(r *http.Request) (viewer, error) {
	tok := contextToken(r)
	if tok == "" {
		return viewer{}, errNoViewer
	}
	var out struct {
		UserID   string   `json:"viewer_user_id"`
		Roles    []string `json:"roles"`
		MatterID *string  `json:"matter_id"`
	}
	if err := s.call(r.Context(), http.MethodPost, "/api/v1/modules/"+ID+"/context-tokens/verify", tok, nil, &out); err != nil {
		// Only the core's refusal of the token means "sign in"; a core that can't be
		// reached or answers 5xx is "can't reach the core" (502), so the caller tries again.
		var ce *coreError
		if errors.As(err, &ce) && ce.Status < http.StatusInternalServerError {
			return viewer{}, errNoViewer
		}
		return viewer{}, fmt.Errorf("texting-telnyx: context check: %w", err)
	}
	v := viewer{UserID: out.UserID, Roles: out.Roles, Token: tok}
	if out.MatterID != nil {
		v.MatterID = *out.MatterID
	}
	return v, nil
}

type inputError struct {
	Status int
	Code   string
	Msg    string
	Extra  map[string]any
}

func (e *inputError) Error() string { return e.Msg }

func notFound() error {
	return &inputError{Status: http.StatusNotFound, Code: "not_found", Msg: "not found"}
}

func unprocessable(msg string, extra map[string]any) error {
	return &inputError{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Msg: msg, Extra: extra}
}

type coreError struct {
	Status int
	Code   string
	Detail string
	Path   string
}

func (e *coreError) Error() string {
	return fmt.Sprintf("core %s: %d %s %s", e.Path, e.Status, e.Code, e.Detail)
}

func success(code int) bool { return code >= http.StatusOK && code < http.StatusMultipleChoices }

func readProblem(resp *http.Response, p string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, int64(maxBodyBytes)))
	var pr struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &pr)
	return &coreError{Status: resp.StatusCode, Code: pr.Code, Detail: pr.Detail, Path: p}
}

func (s *Server) request(ctx context.Context, method, p, tok string, hdr map[string]string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(s.c.Core, "/")+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.c.Token)
	if tok != "" {
		req.Header.Set(contextHeader, tok)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if !success(resp.StatusCode) {
		defer resp.Body.Close()
		return nil, readProblem(resp, p)
	}
	return resp, nil
}

func (s *Server) call(ctx context.Context, method, p, tok string, body, out any) error {
	var rd io.Reader
	hdr := map[string]string{}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
		hdr["Content-Type"] = "application/json"
	}
	resp, err := s.request(ctx, method, p, tok, hdr, rd)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func statusOf(err error) (int, map[string]any) {
	var ie *inputError
	if errors.As(err, &ie) {
		body := map[string]any{"code": ie.Code, "message": ie.Msg}
		for k, v := range ie.Extra {
			body[k] = v
		}
		return ie.Status, body
	}
	var ce *coreError
	if errors.As(err, &ce) {
		switch ce.Status {
		case http.StatusNotFound, http.StatusForbidden:
			return http.StatusNotFound, map[string]any{"code": "not_found", "message": "not found"}
		case http.StatusUnprocessableEntity, http.StatusConflict:
			return ce.Status, map[string]any{"code": ce.Code, "message": ce.Detail}
		}
	}
	if errors.Is(err, errNoViewer) {
		return http.StatusUnauthorized, map[string]any{"code": "unauthenticated", "message": errNoViewer.Error()}
	}
	return http.StatusBadGateway, map[string]any{"code": "core_unavailable", "message": "Telnyx texting can't reach the core right now. Try again in a minute."}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func wantsPage(r *http.Request) string {
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "application/x-www-form-urlencoded") && !strings.HasPrefix(ct, "multipart/form-data") {
		return ""
	}
	if err := parseForm(r); err != nil {
		return ""
	}
	ret := r.FormValue("_return")
	if !strings.HasPrefix(ret, "/") || strings.HasPrefix(ret, "//") || strings.Contains(ret, "..") {
		return ""
	}
	return ret
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, body := statusOf(err)
	if status == http.StatusBadGateway {
		s.c.Log.Printf("texting-telnyx: %s %s: %v", r.Method, r.URL.Path, err)
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") || (r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/")) {
		s.render(w, status, "error", map[string]any{"Status": status, "Body": body, "Context": contextToken(r)})
		return
	}
	writeJSON(w, status, body)
}

func (s *Server) done(w http.ResponseWriter, r *http.Request, status int, v any) {
	if ret := wantsPage(r); ret != "" {
		u, err := url.Parse(ret)
		if err == nil {
			q := u.Query()
			q.Set("context", contextToken(r))
			u.RawQuery = q.Encode()
			http.Redirect(w, r, Prefix+u.String(), http.StatusSeeOther)
			return
		}
	}
	writeJSON(w, status, v)
}

func (s *Server) guard(admin bool, h func(http.ResponseWriter, *http.Request, viewer)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := s.viewer(r)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !v.firm() || (admin && !v.admin()) {
			s.fail(w, r, notFound())
			return
		}
		h(w, r, v)
	}
}

func bind(r *http.Request, out any) error {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		if err := json.NewDecoder(io.LimitReader(r.Body, int64(maxBodyBytes))).Decode(out); err != nil && !errors.Is(err, io.EOF) {
			return unprocessable("the request body is not valid JSON", nil)
		}
		return nil
	}
	if err := parseForm(r); err != nil {
		return unprocessable("the form could not be read", nil)
	}
	rv := reflect.ValueOf(out).Elem()
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		vals, ok := r.Form[name]
		if !ok {
			continue
		}
		fv := rv.Field(i)
		switch fv.Kind() {
		case reflect.String:
			fv.SetString(vals[0])
		case reflect.Bool:
			fv.SetBool(vals[len(vals)-1] == "true" || vals[len(vals)-1] == "on" || vals[len(vals)-1] == "1")
		case reflect.Int:
			n, err := strconv.Atoi(vals[0])
			if err != nil {
				return unprocessable(name+" must be a whole number", nil)
			}
			fv.SetInt(int64(n))
		}
	}
	return nil
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := path.Base(r.PathValue("name"))
	b, err := pagesFS.ReadFile("pages/" + name)
	if err != nil || name != "style.css" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write(b)
}
