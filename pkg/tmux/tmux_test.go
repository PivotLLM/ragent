package tmux

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PivotLLM/ragent/pkg/sshclient"
)

type fakeRunner struct {
	commands []string
	results  map[string]sshclient.Result
	errors   map[string]error
}

func (f *fakeRunner) Run(_ context.Context, command string) (sshclient.Result, error) {
	f.commands = append(f.commands, command)
	if err := f.errors[command]; err != nil {
		return sshclient.Result{}, err
	}
	return f.results[command], nil
}

func TestSanitizeSessionName(t *testing.T) {
	if got, want := SanitizeSessionName(" eric/demo:1 "), "eric-demo-1"; got != want {
		t.Fatalf("SanitizeSessionName() = %q, want %q", got, want)
	}
}

func TestSendLineUsesLiteralTextThenEnter(t *testing.T) {
	runner := &fakeRunner{}
	controller, err := New(runner, WithSessionName("test"))
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	if err := controller.SendLine(context.Background(), "reply with 'ok'"); err != nil {
		t.Fatalf("SendLine returned error: %v", err)
	}

	joined := strings.Join(runner.commands, "\n")
	if !strings.Contains(joined, "tmux send-keys -t 'test' -l -- 'reply with '\"'\"'ok'\"'\"''") {
		t.Fatalf("literal send command missing from %q", joined)
	}
	if !strings.Contains(joined, "tmux send-keys -t 'test' Enter") {
		t.Fatalf("enter command missing from %q", joined)
	}
}

func TestEnsureRegistersNewSession(t *testing.T) {
	runner := &fakeRunner{
		errors: map[string]error{
			"tmux has-session -t 'test'": errors.New("missing"),
		},
	}
	controller, err := New(runner, WithSessionName("test"), WithLogDir("/var/lib/ragent"))
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	if err := controller.Ensure(context.Background(), "exec '/bin/agent'"); err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}

	joined := strings.Join(runner.commands, "\n")
	if !strings.Contains(joined, "tmux new-session -d -s 'test' 'exec '\"'\"'/bin/agent'\"'\"''") {
		t.Fatalf("new-session command missing from %q", joined)
	}
	if !strings.Contains(joined, "mkdir -p '/var/lib/ragent/registry' && printf %s 'session=test\ncommand=exec '\"'\"'/bin/agent'\"'\"'\n' > '/var/lib/ragent/registry/test.session'") {
		t.Fatalf("registry command missing from %q", joined)
	}
}

func TestCloseKillsSessionAndRemovesRegistryMarker(t *testing.T) {
	runner := &fakeRunner{}
	controller, err := New(runner, WithSessionName("test"), WithLogDir("/var/lib/ragent"))
	if err != nil {
		t.Fatalf("New returned error: %v", err)
	}

	if err := controller.Close(context.Background()); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}

	joined := strings.Join(runner.commands, "\n")
	if !strings.Contains(joined, "tmux kill-session -t 'test' 2>/dev/null || true") {
		t.Fatalf("kill-session command missing from %q", joined)
	}
	if !strings.Contains(joined, "rm -f '/var/lib/ragent/registry/test.session'") {
		t.Fatalf("registry cleanup command missing from %q", joined)
	}
}

func TestListRegisteredReturnsLiveSessions(t *testing.T) {
	runner := &fakeRunner{
		results: map[string]sshclient.Result{
			"for f in '/var/lib/ragent/registry'/*.session; do [ -e \"$f\" ] || continue; s=${f##*/}; s=${s%.session}; if tmux has-session -t \"$s\" 2>/dev/null; then printf '%s\\n' \"$s\"; else rm -f \"$f\"; fi; done": {
				Stdout: []byte("alpha\nbeta\n"),
			},
		},
	}

	sessions, err := ListRegistered(context.Background(), runner, "/var/lib/ragent")
	if err != nil {
		t.Fatalf("ListRegistered returned error: %v", err)
	}

	if got, want := strings.Join(sessions, ","), "alpha,beta"; got != want {
		t.Fatalf("ListRegistered() = %q, want %q", got, want)
	}
}
