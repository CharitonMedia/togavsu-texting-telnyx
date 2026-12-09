package textingtelnyx

import (
	"io"
	"net/http"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// events acknowledges core lifecycle webhooks. Telnyx work happens on /hooks/telnyx.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBodyBytes)))
	if err != nil {
		http.Error(w, "unreadable", http.StatusBadRequest)
		return
	}
	if err := modulekit.VerifyWebhookHeaders(s.c.WebhookSecret, r.Header, body, s.now(), webhookSkew); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "bad_signature", "message": "the event signature does not verify"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"handled": true})
}
