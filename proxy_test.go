package textingtelnyx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// ProxyFromEnvironment caches its environment, so the production HTTP client is
// exercised in a fresh process. The local proxy refuses CONNECT, so nothing reaches
// Telnyx; the test only checks that Telnyx traffic goes through the stack's proxy
// to the manifest's one host.
func TestOutboundHTTPSProxy(t *testing.T) {
	if os.Getenv("MODULE_PROXY_TEST_CHILD") == "1" {
		exerciseOutboundProxy(t)
		return
	}
	var mu sync.Mutex
	connects := map[string]int{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("proxy method %s, want CONNECT", r.Method)
		}
		mu.Lock()
		connects[r.Host]++
		mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestOutboundHTTPSProxy$")
	cmd.Env = []string{"MODULE_PROXY_TEST_CHILD=1", "HTTPS_PROXY=" + proxy.URL, "NO_PROXY=core"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("proxy subprocess: %v\n%s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	// MOD-TEL-03 (review P1): pictures go to media.telnyx.com, the manifest's second host.
	if len(connects) != 2 || connects["api.telnyx.com:443"] != 3 || connects["media.telnyx.com:443"] != 1 {
		t.Errorf("proxy destinations = %v, want api.telnyx.com:443 three times and media.telnyx.com:443 once", connects)
	}
}

func exerciseOutboundProxy(t *testing.T) {
	ctx := context.Background()
	core := settingsCore(t, map[string]string{"telnyx_api_key": t.Name(), "messaging_profile_id": t.Name()})
	s := New(Config{Core: core.URL, Now: func() time.Time { return time.Time{} }})
	if _, err := s.ListNumbers(ctx); err == nil {
		t.Fatal("listing numbers passed the refusing proxy")
	}
	if _, err := s.SendMessage(ctx, "num-1", "+15555550199", "Hello", nil); err == nil {
		t.Fatal("sending passed the refusing proxy")
	}
	if _, _, _, err := s.fetchMedia(ctx, "https://api.telnyx.com/v2/media/synthetic", 1024); err == nil {
		t.Fatal("a media fetch passed the refusing proxy")
	}
	if _, _, _, err := s.fetchMedia(ctx, "https://media.telnyx.com/synthetic/image.jpg", 1024); err == nil {
		t.Fatal("a media.telnyx.com fetch passed the refusing proxy")
	}
}
