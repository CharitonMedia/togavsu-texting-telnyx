package textingtelnyx

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

func manifest(t *testing.T) string {
	t.Helper()
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	m, ok := files["togavsu-module.yaml"]
	if !ok {
		t.Fatal("no togavsu-module.yaml in the package")
	}
	return string(m)
}

func TestPackageFiles(t *testing.T) {
	files, err := Files()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	want := "migrations/0001_inbox.sql migrations/0002_carrier_records.sql pending.yaml togavsu-module.yaml"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("package files:\n%s\nwant\n%s", got, want)
	}
}

// TestManifestShape checks the manifest against PRD 10.3 field by field.
func TestManifestShape(t *testing.T) {
	m, err := modulekit.ParseManifest([]byte(manifest(t)))
	if err != nil {
		t.Fatal(err)
	}
	if ID != "texting-telnyx" || Version != "1.1.1" {
		t.Errorf("constants: %s %s", ID, Version)
	}
	if m.ID != ID || m.Name != "Telnyx texting" || m.Version != Version ||
		m.Author != "Chariton Media" || m.License != "Same as Togavsu" || m.Price.Display() != "Included" {
		t.Errorf("identity: %q %q %q %q %q %q", m.ID, m.Name, m.Version, m.Author, m.License, m.Price.Display())
	}
	// PRD 10.3 names api.telnyx.com. media.telnyx.com is added because Telnyx serves
	// inbound MMS pictures from it (review P1, MOD-TEL-03); both on 443 only.
	if len(m.Network) != 2 || m.Network[0].Host != "api.telnyx.com" || m.Network[1].Host != "media.telnyx.com" ||
		m.Network[0].Port != 443 || m.Network[1].Port != 443 {
		t.Errorf("network: %+v", m.Network)
	}
	var scopes []string
	for _, p := range m.Permissions {
		scopes = append(scopes, p.Scope)
	}
	// layouts:read and layouts:write let the setup tab draw and save each person's
	// arrangement (core PRD 8.6).
	if got := strings.Join(scopes, " "); got != "contracts:provide files:read settings:read layouts:read layouts:write" {
		t.Errorf("scopes: %s", got)
	}
	if len(m.InboundWebhooks) != 1 || m.InboundWebhooks[0].Path != "/hooks/telnyx" || HookPath != "/hooks/texting-telnyx/"+m.InboundWebhooks[0].ID {
		t.Errorf("inbound webhooks: %+v", m.InboundWebhooks)
	}
	if len(m.Provides) != 1 || m.Provides[0].Contract != "sms.provider.v1" || len(m.Consumes) != 0 {
		t.Errorf("provides %+v consumes %+v", m.Provides, m.Consumes)
	}
	var ops []string
	for _, op := range m.Provides[0].Operations {
		ops = append(ops, op.Name+"="+op.Path)
	}
	if got := strings.Join(ops, " "); got != "numbers=/contracts/sms/numbers send=/contracts/sms/send media=/contracts/sms/media media_filed=/contracts/sms/media_filed" {
		t.Errorf("operations: %s", got)
	}
	type spec struct {
		Label, Default string
		Secret         bool
	}
	keys := map[string]spec{}
	for _, s := range m.Settings {
		keys[s.Key] = spec{Label: s.Label, Default: s.Default, Secret: s.Secret}
	}
	if !keys["telnyx_api_key"].Secret || keys["messaging_profile_id"].Label == "" || keys["webhook_public_key"].Label == "" {
		t.Errorf("settings: %+v", m.Settings)
	}
	if keys["inbox_interval_seconds"].Default != "15" || keys["retention_days"].Default != "30" {
		t.Errorf("PRD defaults: %+v", m.Settings)
	}
	for _, s := range m.Settings {
		if settingHelp[s.Key] == "" {
			t.Errorf("setting %s has no help text", s.Key)
		}
		if !strings.Contains(manifest(t), "**"+s.Label+":**") {
			t.Errorf("the settings help page doesn't explain %s", s.Label)
		}
	}
	if m.Help.Heading != "Telnyx texting" {
		t.Error("help heading")
	}
}

func TestManifestPathsServed(t *testing.T) {
	_ = manifest(t)
	h := New(Config{}).Handler()
	checks := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/setup", http.StatusUnauthorized},
		{http.MethodGet, "/numbers", http.StatusUnauthorized},
		{http.MethodGet, "/api/setup", http.StatusUnauthorized},
		{http.MethodGet, "/api/numbers", http.StatusUnauthorized},
		{http.MethodPost, "/events", http.StatusUnauthorized},
		{http.MethodGet, "/api/openapi.json", http.StatusOK},
	}
	for _, c := range checks {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.want)
		}
	}
	for _, p := range []string{"/hooks/telnyx", "/contracts/sms/numbers", "/contracts/sms/send", "/contracts/sms/media", "/contracts/sms/media_filed"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, nil))
		if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d", p, rec.Code)
		}
	}
}

func TestMigrationRules(t *testing.T) {
	files, _ := Files()
	coreFK := regexp.MustCompile(`REFERENCES core\.[a-z_]+ \(id\)( ON DELETE [A-Z ]+)?`)
	for name, b := range files {
		if !strings.HasPrefix(name, "migrations/") {
			continue
		}
		var stmts []string
		for _, line := range strings.Split(string(b), "\n") {
			if i := strings.Index(line, "--"); i >= 0 {
				line = line[:i]
			}
			stmts = append(stmts, line)
		}
		for _, st := range strings.Split(strings.Join(stmts, "\n"), ";") {
			st = strings.TrimSpace(st)
			if st == "" {
				continue
			}
			if !regexp.MustCompile(`^CREATE (TABLE|INDEX|UNIQUE INDEX|VIEW) `).MatchString(st) {
				t.Errorf("%s: statement %q", name, st[:min(40, len(st))])
			}
		}
		for _, fk := range coreFK.FindAllStringSubmatch(string(b), -1) {
			if fk[1] != " ON DELETE RESTRICT" {
				t.Errorf("%s: %s", name, fk[0])
			}
		}
	}
}
