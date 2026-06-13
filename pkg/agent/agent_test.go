package agent

import (
	"strings"
	"testing"
)

func TestRemoteCommandQuotesProgramAndArgs(t *testing.T) {
	got := remoteCommand("/home/eric/bin/tool", []string{"--model", "opus's", ""})
	want := "exec '/home/eric/bin/tool' '--model' 'opus'\"'\"'s' ''"
	if got != want {
		t.Fatalf("remoteCommand() = %q, want %q", got, want)
	}
}

func TestAppendRequestSuffixNormalizesTTYEnter(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		suffix string
		want   string
	}{
		{name: "adds carriage return", input: "hello", suffix: "\r", want: "hello\r"},
		{name: "replaces trailing line feed", input: "hello\n", suffix: "\r", want: "hello\r"},
		{name: "replaces trailing crlf", input: "hello\r\n", suffix: "\r", want: "hello\r"},
		{name: "keeps existing carriage return", input: "hello\r", suffix: "\r", want: "hello\r"},
		{name: "keeps non tty line feed", input: "hello\n", suffix: "\n", want: "hello\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(appendRequestSuffix([]byte(tt.input), tt.suffix)); got != tt.want {
				t.Fatalf("appendRequestSuffix() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCleanTerminalOutputExtractsMarkedAnswer(t *testing.T) {
	raw := []byte("\x1b[38;5;246m● high · /effort\r\n" +
		"\x1b[48;5;237m❯ reply with 'ok'\r\n" +
		"\x1b[38;5;231m●\x1b[3G\x1b[39mok\r\n" +
		"\x1b[38;5;246m✻ Cogitated for 1s\r\n")

	if got, want := string(cleanTerminalOutput(raw)), "ok\n"; got != want {
		t.Fatalf("cleanTerminalOutput() = %q, want %q", got, want)
	}
}

func TestLikelyAnswerSkipsStatus(t *testing.T) {
	for _, value := range []string{"high · /effort", "bypass permissions on", "Using Opus · /model"} {
		if isLikelyMarkedAnswer(value) {
			t.Fatalf("isLikelyMarkedAnswer(%q) = true, want false", value)
		}
	}
	if !isLikelyMarkedAnswer("ok") {
		t.Fatal("isLikelyMarkedAnswer(\"ok\") = false, want true")
	}
}

func TestTerminalLinesStripsEscapes(t *testing.T) {
	lines := terminalLines([]byte("\x1b[38;5;231m●\x1b[3G\x1b[39mok\r\n"))
	got := strings.TrimSpace(strings.Join(lines, "\n"))
	if got != "●ok" {
		t.Fatalf("terminalLines() = %q, want %q", got, "●ok")
	}
}
