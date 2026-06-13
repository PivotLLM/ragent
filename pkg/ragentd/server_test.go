package ragentd

import (
	"crypto/tls"
	"path/filepath"
	"testing"
)

func TestServerGeneratesSelfSignedCertificate(t *testing.T) {
	stateDir := t.TempDir()
	server, err := New(Config{
		StateDir: stateDir,
	})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	if _, err := server.tlsCertificate("127.0.0.1"); err != nil {
		t.Fatalf("tlsCertificate returned error: %v", err)
	}
	if _, err := tls.LoadX509KeyPair(
		filepath.Join(stateDir, "tls.crt"),
		filepath.Join(stateDir, "tls.key"),
	); err != nil {
		t.Fatalf("generated certificate did not load: %v", err)
	}
}

func TestServerRejectsClientSuppliedProgram(t *testing.T) {
	server, err := New(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	resp := server.Handle(t.Context(), Request{
		Type:    "send",
		Target:  "eric@127.0.0.1",
		Program: "/bin/tool",
		Text:    "hello",
	})
	if resp.Type != "error" {
		t.Fatalf("response type = %q, want error", resp.Type)
	}
	if resp.Error == "" {
		t.Fatal("expected error text")
	}
}
