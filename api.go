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
	paths := map[string]any{}
	for _, rt := range s.routes() {
		if rt.Path == "/api/openapi.json" || rt.Path == "/api/{$}" || !strings.HasPrefix(rt.Path, "/api/") {
			continue
		}
		key := Prefix + rt.Path
		item, _ := paths[key].(map[string]any)
		if item == nil {
			item = map[string]any{}
		}
		item[httpMethodKey(rt.Method)] = map[string]any{
			"summary": rt.Summary,
			"parameters": []any{map[string]any{
				"name": "context", "in": "query", "required": true,
				"description": "An admin's context token from the core.",
				"schema":      map[string]any{"type": "string"},
			}},
			"responses": map[string]any{
				"200": map[string]any{"description": "OK"},
				"401": map[string]any{"description": "No valid context token"},
				"404": map[string]any{"description": "Not an admin"},
			},
		}
		paths[key] = item
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":   "Telnyx texting (texting-telnyx)",
			"version": Version,
		},
		"paths": paths,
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
