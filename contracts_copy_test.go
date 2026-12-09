package textingtelnyx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The batch 3 contract text this module was built to. A copy in docs/contracts/ is
// never edited here: a change lands in the core first and the copy follows (CU3-01).
var contractCopies = map[string]string{
	"sms.provider.v1.md":  "2364d86ca4db3e0e6777444c445c71044832961e377cdd22b96150e4b4147769",
	"sms.send.v1.md":      "fbbf046311f3e99c4158a22d8d0a0b96f2af12f8be4ec60a4fe9058fb724fac1",
	"payment.plans.v1.md": "8e4c91cb748ee866fe6807fb52947567d50c761ef1c8eae878db1e4a5c1f85ef",
	"README.md":           "05f17a547448e1a9c7dc362f32c18bbbbc5c01018806dbd23de704461e073a33",
}

// TestContractCopiesUnchanged fails when a copy in docs/contracts/ differs from the
// core's file at the pinned core revision. Until the pinned core ships the batch 3
// contracts folder, it holds each copy to the text it was built from.
func TestContractCopiesUnchanged(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/CharitonMedia/togavsu").Output()
	if err != nil {
		t.Fatalf("find the pinned core: %v", err)
	}
	coreDir := strings.TrimSpace(string(out))
	for name, want := range contractCopies {
		local, err := os.ReadFile(filepath.Join("docs", "contracts", name))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(local)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("docs/contracts/%s was edited; change the core's copy first", name)
		}
		core, err := os.ReadFile(filepath.Join(coreDir, "docs", "modules", "contracts", name))
		if err != nil {
			t.Logf("the pinned core doesn't ship docs/modules/contracts/%s yet", name)
			continue
		}
		if !bytes.Equal(core, local) {
			t.Errorf("docs/contracts/%s differs from the pinned core's copy", name)
		}
	}
}
