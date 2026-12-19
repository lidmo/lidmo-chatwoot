package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenSecretFile_FailsFastIfExistsAndKeepsContent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.env")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openSecretFile(p); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("want explicit exists error, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Fatalf("existing file clobbered: %q", b)
	}
}

func TestOpenSecretFile_Creates0600(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.env")
	f, err := openSecretFile(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}
}
