package main

import (
	"context"
	"fmt"
	"os"

	"github.com/PivotLLM/ragent/pkg/cli"
	"github.com/PivotLLM/ragent/pkg/ragentd"
)

func main() {
	app := cli.New(
		cli.WithArgs(os.Args[1:]),
		cli.WithStdin(os.Stdin),
		cli.WithStdout(os.Stdout),
		cli.WithStderr(os.Stderr),
		cli.WithDefaults(defaults()),
	)

	if err := app.Run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func defaults() ragentd.Defaults {
	return ragentd.Defaults{
		Applications: map[string]ragentd.ApplicationConfig{
			"claude": {Command: "claude"},
			"codex":  {Command: "codex"},
			"gemini": {Command: "gemini"},
			"agy":    {Command: "agy"},
		},
		PromptResponses: []ragentd.PromptResponseConfig{
			{
				Name: "claude-workspace-trust",
				Contains: []string{
					"Quick safety check",
					"Yes, I trust this folder",
					"Enter to confirm",
				},
				Response: "\r",
			},
			{
				Name: "claude-bypass-permissions",
				Contains: []string{
					"WARNING: Claude Code running in Bypass Permissions mode",
					"Yes, I accept",
					"Enter to confirm",
				},
				Response: "2\r",
			},
		},
		ReadySignals: []ragentd.ReadySignalConfig{
			{
				Name:     "claude-code-ready",
				Contains: []string{"❯", "/model"},
			},
			{
				Name:     "claude-code-ready-bypass",
				Contains: []string{"❯", "bypass permissions on"},
			},
		},
	}
}
