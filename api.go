package textingtelnyx

import (
	"net/http"
	"strings"
)

func (s *Server) setupAPI(w http.ResponseWriter, r *http.Request, _ viewer) {
	writeJSON(w, http.StatusOK, s.setupData(r.Context()))
}

func (s *Server) numbersAPI(w http.ResponseWriter, r *http.Request, _ viewer) {
	writeJSON(w, http.StatusOK, s.numbersData(r.Context()))
}

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	// Paths are relative to servers[0] (/m/texting-telnyx): the core's module tool
	// dispatcher adds the module prefix itself.
	paths := map[string]any{}
	for _, rt := range s.routes() {
		if rt.Path == "/api/openapi.json" || rt.Path == "/api/{$}" || !strings.HasPrefix(rt.Path, "/api/") {
			continue
		}
		item, _ := paths[rt.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
		}
		params := []any{map[string]any{
			"name": "context", "in": "query", "required": rt.OpID == "",
			"description": "An admin's context token from the core.",
			"schema":      map[string]any{"type": "string"},
		}}
		for _, seg := range strings.Split(rt.Path, "/") {
			if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
				params = append(params, map[string]any{"name": strings.Trim(seg, "{}"), "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
			}
		}
		op := map[string]any{
			"summary": rt.Summary,
			"responses": map[string]any{
				"200": map[string]any{"description": "OK"},
				"401": map[string]any{"description": "No valid context token"},
				"404": map[string]any{"description": "Not an admin"},
			},
		}
		if rt.OpID != "" {
			op["operationId"] = rt.OpID
			op["security"] = []any{map[string]any{"contextToken": []any{}}}
			if rt.Method != http.MethodGet {
				params = append(params, map[string]any{"name": "Idempotency-Key", "in": "header", "required": false,
					"description": "Passed on to the core, so a retried change is made once", "schema": map[string]any{"type": "string"}})
			}
		}
		if rt.Body != nil {
			op["requestBody"] = map[string]any{"required": false, "content": map[string]any{"application/json": map[string]any{"schema": rt.Body}}}
		}
		op["parameters"] = params
		item[httpMethodKey(rt.Method)] = op
		paths[rt.Path] = item
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "Telnyx texting (texting-telnyx)",
			"version": Version,
		},
		"servers": []any{map[string]any{"url": Prefix}},
		"paths":   paths,
		"components": map[string]any{"securitySchemes": map[string]any{"contextToken": map[string]any{
			"type": "apiKey", "in": "header", "name": contextHeader, "description": "An admin's context token from the core."}}},
	})
}

func httpMethodKey(m string) string {
	switch m {
	case http.MethodPost:
		return "post"
	case http.MethodPut:
		return "put"
	case http.MethodDelete:
		return "delete"
	default:
		return "get"
	}
}
