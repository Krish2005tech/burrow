package token

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tokens")
	s := NewStore(dir)
	if _, ok, err := s.Authenticate("burrow_x"); ok || err != nil {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	tok, rec, err := s.Create("laptop")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.Create("ci")
	if err != nil {
		t.Fatal(err)
	}
	if tok == other {
		t.Fatal("tokens repeat")
	}
	if id, ok, err := s.Authenticate(tok); !ok || id != rec.ID || err != nil {
		t.Errorf("valid token: id=%q ok=%v err=%v", id, ok, err)
	}
	for _, bad := range []string{"", "burrow_", tok[:len(tok)-1], tok + "x", strings.TrimPrefix(tok, prefix), rec.SHA256} {
		if _, ok, _ := s.Authenticate(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}

	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != 2 {
		t.Errorf("files = %v", files)
	}
	for _, f := range files {
		data, _ := os.ReadFile(f)
		if strings.Contains(string(data), strings.TrimPrefix(tok, prefix)) {
			t.Error("token stored in clear text")
		}
	}

	if err := s.Revoke("../" + rec.ID); err == nil {
		t.Error("path traversal accepted")
	}
	if err := s.Revoke(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Authenticate(tok); ok {
		t.Error("revoked token accepted")
	}
	if _, ok, _ := s.Authenticate(other); !ok {
		t.Error("revoking one token broke another")
	}
}
