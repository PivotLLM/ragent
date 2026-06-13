package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PivotLLM/ragent/pkg/ragentd"
)

func TestRunReturnsUsageForMissingArgumentsWithoutConfig(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	app := New(
		WithArgs([]string{"-no-config"}),
		WithStdout(&stdout),
		WithStderr(&stderr),
	)

	err := app.Run(context.Background())
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("Run error = %v, want ErrUsage", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("stderr = %q, want usage", stderr.String())
	}
}

func TestRunHelpWritesUsageToStdout(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	app := New(
		WithArgs([]string{"-h"}),
		WithStdout(&stdout),
		WithStderr(&stderr),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("stdout = %q, want usage", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestParseUsesConfigFileWhenNoArgs(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"target":        "user@host",
		"program":       "/bin/agent",
		"program_args":  []string{"--interactive"},
		"tty":           true,
		"idle_timeout":  "7s",
		"request_delay": "2s",
	})

	app := New(WithArgs([]string{"-config", configPath}))
	cfg, help, err := app.parse()
	if err != nil {
		t.Fatalf("parse returned error: %v", err)
	}
	if help {
		t.Fatal("help = true, want false")
	}
	if cfg.target != "user@host" || cfg.program != "/bin/agent" {
		t.Fatalf("target/program = %q/%q", cfg.target, cfg.program)
	}
	if got := strings.Join(cfg.programArgs, ","); got != "--interactive" {
		t.Fatalf("programArgs = %q", got)
	}
	if !cfg.tty {
		t.Fatal("tty = false, want true")
	}
	if cfg.responseIdleTimeout.String() != "7s" {
		t.Fatalf("idle timeout = %s, want 7s", cfg.responseIdleTimeout)
	}
}

func TestParseCommandLineOverridesConfig(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"target":  "configured@host",
		"program": "/bin/configured",
		"tty":     true,
	})

	app := New(WithArgs([]string{"-config", configPath, "-no-tty", "user@host", "/bin/agent", "--arg"}))
	cfg, _, err := app.parse()
	if err != nil {
		t.Fatalf("parse returned error: %v", err)
	}
	if cfg.target != "user@host" || cfg.program != "/bin/agent" {
		t.Fatalf("target/program = %q/%q", cfg.target, cfg.program)
	}
	if got := strings.Join(cfg.programArgs, ","); got != "--arg" {
		t.Fatalf("programArgs = %q", got)
	}
	if cfg.tty {
		t.Fatal("tty = true, want false")
	}
}

func TestParseReadySignalsFromConfig(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"target":  "user@host",
		"program": "/bin/agent",
		"ready_signals": []map[string]any{
			{"name": "prompt", "contains": []string{">"}},
		},
	})

	app := New(WithArgs([]string{"-config", configPath}))
	cfg, _, err := app.parse()
	if err != nil {
		t.Fatalf("parse returned error: %v", err)
	}
	if !cfg.readySignalsSet || len(cfg.readySignals) != 1 {
		t.Fatalf("ready signals = %#v, set=%v", cfg.readySignals, cfg.readySignalsSet)
	}
}

func TestDaemonListPrintsSessions(t *testing.T) {
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "list" {
			t.Fatalf("request type = %q, want list", req.Type)
		}
		return ragentd.Response{Type: "sessions", Sessions: []ragentd.SessionRecord{
			{ID: "alpha", Target: "eric@127.0.0.1"},
			{ID: "beta", Target: "eric@example.com"},
		}}
	})

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	app := New(
		WithArgs([]string{"daemon", "-listen", address, "list"}),
		WithStdout(&stdout),
		WithStderr(&stderr),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := stdout.String(), "alpha\teric@127.0.0.1\nbeta\teric@example.com\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
}

func TestDaemonSendReadsStdinAndPrintsResponseText(t *testing.T) {
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "send" {
			t.Fatalf("request type = %q, want send", req.Type)
		}
		if req.Session != "work" {
			t.Fatalf("request session = %q, want work", req.Session)
		}
		if req.Text != "hello\n" {
			t.Fatalf("request text = %q, want hello newline", req.Text)
		}
		return ragentd.Response{Type: "response", Session: "work", Text: "ok\n"}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"daemon", "-listen", address, "send", "-session", "work"}),
		WithStdin(strings.NewReader("hello\n")),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := stdout.String(), "ok\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestDaemonCloseSendsCloseRequest(t *testing.T) {
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "close" {
			t.Fatalf("request type = %q, want close", req.Type)
		}
		if req.Session != "work" {
			t.Fatalf("request session = %q, want work", req.Session)
		}
		return ragentd.Response{Type: "closed", Session: "work"}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"daemon", "-listen", address, "close", "-session", "work"}),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestDaemonRequestPrintsRawJSONResponse(t *testing.T) {
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "list" {
			t.Fatalf("request type = %q, want list", req.Type)
		}
		return ragentd.Response{ID: "1", Type: "sessions", Sessions: []ragentd.SessionRecord{{ID: "default", Target: "eric@127.0.0.1"}}}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"daemon", "-listen", address, "request", `{"id":"1","type":"list"}`}),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := stdout.String(), "{\"id\":\"1\",\"type\":\"sessions\",\"sessions\":[{\"id\":\"default\",\"target\":\"eric@127.0.0.1\",\"program\":\"\",\"tmux_session\":\"\",\"created_at\":\"0001-01-01T00:00:00Z\",\"updated_at\":\"0001-01-01T00:00:00Z\"}]}\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestPersistentCreatesSessionForTargetAndPrintsJSON(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"applications": map[string]any{
			"tool": map[string]any{
				"command": "/bin/agent",
			},
		},
	})
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "send" {
			t.Fatalf("request type = %q, want send", req.Type)
		}
		if req.Target != "eric@127.0.0.1" {
			t.Fatalf("request target = %q, want eric@127.0.0.1", req.Target)
		}
		if req.Session != "" {
			t.Fatalf("request session = %q, want empty", req.Session)
		}
		if req.Application != "tool" {
			t.Fatalf("request application = %q, want tool", req.Application)
		}
		return ragentd.Response{Type: "response", Session: "abc123", Target: req.Target, Text: "Ottawa\n"}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"-config", configPath, "-listen", address, "eric@127.0.0.1:tool", "-p"}),
		WithStdin(strings.NewReader("what is the capital of Canada\n")),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := stdout.String(), "{\"type\":\"response\",\"session\":\"abc123\",\"target\":\"eric@127.0.0.1\",\"text\":\"Ottawa\\n\"}\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestPersistentResolvesProgramFromTargetSuffix(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"applications": map[string]any{
			"tool": map[string]any{
				"command": "/opt/bin/tool",
				"args":    []string{"--model", "sonnet"},
			},
		},
	})
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Target != "eric@127.0.0.1" {
			t.Fatalf("request target = %q, want eric@127.0.0.1", req.Target)
		}
		if req.Application != "tool" {
			t.Fatalf("request application = %q, want tool", req.Application)
		}
		return ragentd.Response{Type: "response", Session: "abc123", Target: req.Target, Text: "Ottawa\n"}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"-config", configPath, "-listen", address, "eric@127.0.0.1:tool", "-p"}),
		WithStdin(strings.NewReader("what is the capital of Canada\n")),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestPersistentResumesSessionByIDAndPrintsJSON(t *testing.T) {
	configPath := writeTestConfig(t, map[string]any{
		"program": "/bin/agent",
	})
	address := serveDaemonResponse(t, func(req ragentd.Request) ragentd.Response {
		if req.Type != "send" {
			t.Fatalf("request type = %q, want send", req.Type)
		}
		if req.Session != "abc123" {
			t.Fatalf("request session = %q, want abc123", req.Session)
		}
		if req.Target != "" {
			t.Fatalf("request target = %q, want empty", req.Target)
		}
		return ragentd.Response{Type: "response", Session: "abc123", Target: "eric@127.0.0.1", Text: "About 1 million\n"}
	})

	var stdout bytes.Buffer
	app := New(
		WithArgs([]string{"-config", configPath, "-listen", address, "-r", "abc123", "-p"}),
		WithStdin(strings.NewReader("how many people live there?\n")),
		WithStdout(&stdout),
	)

	if err := app.Run(context.Background()); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := stdout.String(), "{\"type\":\"response\",\"session\":\"abc123\",\"target\":\"eric@127.0.0.1\",\"text\":\"About 1 million\\n\"}\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func writeTestConfig(t *testing.T, values map[string]any) string {
	t.Helper()

	data, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}

	path := filepath.Join(t.TempDir(), "ragent.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}

func serveDaemonResponse(t *testing.T, handler func(ragentd.Request) ragentd.Response) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/request" {
			t.Errorf("path = %q, want /v1/request", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req ragentd.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := json.NewEncoder(w).Encode(handler(req)); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	return server.URL
}
