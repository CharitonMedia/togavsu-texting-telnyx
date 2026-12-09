package main

import (
	"crypto/ed25519"
	"strings"
	"testing"

	textingtelnyx "github.com/CharitonMedia/togavsu-texting-telnyx"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

func TestBuild(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := textingtelnyx.Files()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := build(priv, map[string][]byte{modulekit.ManifestFile: []byte("id: texting-telnyx\n")}); err == nil {
		t.Fatal("an incomplete manifest was signed")
	}
	signed, notes, err := build(priv, files)
	if err != nil {
		t.Fatalf("build with a valid key: %v", err)
	}
	for _, n := range notes {
		if strings.HasPrefix(n, "pending ") {
			t.Errorf("%s", n)
		} else {
			t.Log(n)
		}
	}
	v, ms, err := modulekit.VerifyFile(signed, []modulekit.TrustedKey{modulekit.Trust(pub)})
	if err != nil {
		t.Fatal(err)
	}
	if v.ModuleID != textingtelnyx.ID || v.Version != textingtelnyx.Version || len(ms) != 2 {
		t.Fatalf("verified %s %s with %d migrations", v.ModuleID, v.Version, len(ms))
	}
	pkg, err := modulekit.ReadPackage(v.Package)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pkg.Files[modulekit.PendingFile]; ok {
		t.Fatal("the signed package ships pending.yaml")
	}
	if refs := modulekit.CheckAll(pkg.Files); len(refs) != 0 {
		t.Fatalf("the signed files are refused: %v", refs)
	}
}
