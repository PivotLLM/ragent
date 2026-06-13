package ragentd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryPersistsSessionRecords(t *testing.T) {
	dir := t.TempDir()
	registry, err := NewRegistry(dir)
	if err != nil {
		t.Fatalf("NewRegistry returned error: %v", err)
	}

	record, err := registry.Create("eric@127.0.0.1", "/bin/agent", []string{"--flag"})
	if err != nil {
		t.Fatalf("Create returned error: %v", err)
	}

	reopened, err := NewRegistry(dir)
	if err != nil {
		t.Fatalf("reopen NewRegistry returned error: %v", err)
	}
	got, err := reopened.Get(record.ID)
	if err != nil {
		t.Fatalf("Get returned error: %v", err)
	}

	if got.ID != record.ID {
		t.Fatalf("ID = %q, want %q", got.ID, record.ID)
	}
	if got.Target != "eric@127.0.0.1" {
		t.Fatalf("Target = %q, want eric@127.0.0.1", got.Target)
	}
	if got.TmuxSession == "" {
		t.Fatal("TmuxSession is empty")
	}
	if len(got.ProgramArgs) != 1 || got.ProgramArgs[0] != "--flag" {
		t.Fatalf("ProgramArgs = %#v, want --flag", got.ProgramArgs)
	}
}

func TestLoadConfigCreatesDefaultConfigWithoutApplicationsWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ragent")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig returned error: %v", err)
	}
	if len(cfg.Applications) != 0 {
		t.Fatalf("Applications = %#v, want empty", cfg.Applications)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated config: %v", err)
	}
	for _, value := range []string{`"claude"`, `"codex"`, `"gemini"`, `"agy"`} {
		if strings.Contains(string(data), value) {
			t.Fatalf("generated config contains application-specific default %s:\n%s", value, string(data))
		}
	}
}

func TestLoadConfigWritesSuppliedDefaultApplicationsWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ragent")
	defaults := Defaults{
		Applications: map[string]ApplicationConfig{
			"tool": {Command: "tool", Args: []string{"--flag"}},
		},
	}

	cfg, err := LoadConfig(path, defaults)
	if err != nil {
		t.Fatalf("LoadConfig returned error: %v", err)
	}
	if cfg.Applications["tool"].Command != "tool" {
		t.Fatalf("tool command = %q, want tool", cfg.Applications["tool"].Command)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated config: %v", err)
	}
	if !strings.Contains(string(data), `"applications"`) || !strings.Contains(string(data), `"tool"`) {
		t.Fatalf("generated config missing supplied application:\n%s", string(data))
	}
}

func TestApplicationConfigManagement(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ragent")

	if err := AddApplication(path, "tool", ApplicationConfig{Command: "/bin/tool", Args: []string{"--flag"}}); err != nil {
		t.Fatalf("AddApplication returned error: %v", err)
	}
	applications, err := ListApplications(path)
	if err != nil {
		t.Fatalf("ListApplications returned error: %v", err)
	}
	if applications["tool"].Command != "/bin/tool" {
		t.Fatalf("tool command = %q, want /bin/tool", applications["tool"].Command)
	}
	if len(applications["tool"].Args) != 1 || applications["tool"].Args[0] != "--flag" {
		t.Fatalf("tool args = %#v, want --flag", applications["tool"].Args)
	}

	if err := RemoveApplication(path, "tool"); err != nil {
		t.Fatalf("RemoveApplication returned error: %v", err)
	}
	applications, err = ListApplications(path)
	if err != nil {
		t.Fatalf("ListApplications after remove returned error: %v", err)
	}
	if _, ok := applications["tool"]; ok {
		t.Fatalf("tool still present after remove: %#v", applications)
	}
}

func TestLoadConfigUsesEnvironmentWithoutCreatingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ragent")
	t.Setenv("RAGENT_LISTEN", "https://0.0.0.0:9999")
	t.Setenv("RAGENT_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	t.Setenv("RAGENT_TLS_CERT", "/tmp/cert.pem")
	t.Setenv("RAGENT_TLS_KEY", "/tmp/key.pem")
	t.Setenv("RAGENT_APPLICATIONS", `tool="/opt/my tool/bin/tool" --flag "two words";other=/bin/other`)

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig returned error: %v", err)
	}
	if cfg.ListenAddress != "https://0.0.0.0:9999" {
		t.Fatalf("ListenAddress = %q, want env value", cfg.ListenAddress)
	}
	if cfg.TLSCertPath != "/tmp/cert.pem" || cfg.TLSKeyPath != "/tmp/key.pem" {
		t.Fatalf("TLS paths = %q/%q, want env values", cfg.TLSCertPath, cfg.TLSKeyPath)
	}
	if got := cfg.Applications["tool"]; got.Command != "/opt/my tool/bin/tool" || len(got.Args) != 2 || got.Args[1] != "two words" {
		t.Fatalf("tool application = %#v", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config file exists or unexpected stat error: %v", err)
	}
}
