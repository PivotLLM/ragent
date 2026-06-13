package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	ossignal "os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/PivotLLM/ragent/pkg/agent"
	"github.com/PivotLLM/ragent/pkg/ragentd"
)

var ErrUsage = errors.New("usage: ragent [flags] user@host /path/to/program [program args...]")
var ErrDaemonUsage = errors.New("usage: ragent daemon [flags] send|list|close|request")

type CLI struct {
	args     []string
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	defaults ragentd.Defaults
}

type Option func(*CLI)

func New(options ...Option) *CLI {
	c := &CLI{
		args:   os.Args[1:],
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}

	for _, option := range options {
		if option != nil {
			option(c)
		}
	}

	return c
}

func WithArgs(args []string) Option {
	return func(c *CLI) {
		c.args = append([]string(nil), args...)
	}
}

func WithStdin(stdin io.Reader) Option {
	return func(c *CLI) {
		if stdin != nil {
			c.stdin = stdin
		}
	}
}

func WithStdout(stdout io.Writer) Option {
	return func(c *CLI) {
		if stdout != nil {
			c.stdout = stdout
		}
	}
}

func WithStderr(stderr io.Writer) Option {
	return func(c *CLI) {
		if stderr != nil {
			c.stderr = stderr
		}
	}
}

func WithDefaults(defaults ragentd.Defaults) Option {
	return func(c *CLI) {
		c.defaults = defaults
	}
}

func (c *CLI) Run(ctx context.Context) error {
	if len(c.args) > 0 && c.args[0] == "daemon" {
		return c.runDaemon(ctx, c.args[1:])
	}
	if hasArg(c.args, "-p") {
		return c.runPersistent(ctx)
	}

	config, help, err := c.parse()
	if help {
		c.writeUsage(c.stdout)
		return nil
	}
	if err != nil {
		c.writeUsage(c.stderr)
		return err
	}

	input, err := io.ReadAll(c.stdin)
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}

	options := []agent.Option{
		agent.WithSSHPath(config.sshPath),
		agent.WithExtraSSHArgs(config.sshArgs...),
		agent.WithIdentityFiles(config.identityFiles...),
		agent.WithKnownHostsPath(config.knownHostsPath),
		agent.WithInsecureHostKey(config.insecureHostKey),
		agent.WithConnectTimeout(config.connectTimeout),
		agent.WithTTY(config.tty),
		agent.WithSessionName(config.sessionName),
		agent.WithRemoteLogDir(config.remoteLogDir),
		agent.WithInitialRequestDelay(config.initialRequestDelay),
		agent.WithResponseIdleTimeout(config.responseIdleTimeout),
		agent.WithCommandTimeout(config.commandTimeout),
		agent.WithCleanTTYOutput(!config.rawTTYOutput),
	}
	if config.noAutoConfirm {
		options = append(options, agent.WithPromptResponses())
	}
	if config.readySignalsSet {
		options = append(options, agent.WithReadySignals(config.readySignals...))
	}

	runner, err := agent.New(options...)
	if err != nil {
		return err
	}

	output, err := runner.Request(ctx, config.target, config.program, config.programArgs, input)
	if len(output) > 0 {
		if _, writeErr := c.stdout.Write(output); writeErr != nil {
			return fmt.Errorf("write stdout: %w", writeErr)
		}
	}
	if err != nil {
		return err
	}

	return nil
}

func (c *CLI) runDaemon(ctx context.Context, args []string) error {
	var configPath string
	var listen string
	var tlsCert string
	var tlsKey string
	var stateDir string
	var timeout time.Duration
	var insecureSkipVerify bool

	fs := flag.NewFlagSet("ragent daemon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&configPath, "config", configPath, "path to config file")
	fs.StringVar(&listen, "listen", "", "ragent daemon HTTP(S) address")
	fs.StringVar(&tlsCert, "tls-cert", "", "TLS certificate path")
	fs.StringVar(&tlsKey, "tls-key", "", "TLS private key path")
	fs.StringVar(&stateDir, "state-dir", "", "daemon state directory")
	fs.DurationVar(&timeout, "timeout", ragentd.DefaultClientTimeout, "daemon request timeout")
	fs.BoolVar(&insecureSkipVerify, "insecure-skip-verify", false, "skip TLS certificate verification")
	if err := fs.Parse(args); err != nil {
		c.writeDaemonUsage(c.stderr)
		return err
	}

	remaining := fs.Args()
	if len(remaining) == 0 {
		c.writeDaemonUsage(c.stderr)
		return ErrDaemonUsage
	}

	config, err := ragentd.LoadConfig(configPath, c.defaults)
	if err != nil {
		return err
	}
	if listen == "" {
		listen = config.ListenAddress
	}
	if tlsCert != "" {
		config.TLSCertPath = tlsCert
	}
	if tlsKey != "" {
		config.TLSKeyPath = tlsKey
	}
	if stateDir != "" {
		config.StateDir = stateDir
	}

	command := remaining[0]
	commandArgs := remaining[1:]
	if command == "serve" {
		config.ListenAddress = listen
		server, err := ragentd.New(config)
		if err != nil {
			return err
		}
		ctx, stop := ossignal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		fmt.Fprintf(c.stderr, "ragent daemon listening on %s\n", config.ListenAddress)
		if err := server.ListenAndServe(ctx); err != nil && ctx.Err() == nil {
			return err
		}
		return nil
	}

	client, err := ragentd.NewClient(
		ragentd.WithAddress(listen),
		ragentd.WithClientTimeout(timeout),
		ragentd.WithInsecureSkipVerify(insecureSkipVerify),
	)
	if err != nil {
		return err
	}

	switch command {
	case "send":
		return c.runDaemonSend(ctx, client, commandArgs)
	case "list":
		return c.runDaemonList(ctx, client, commandArgs)
	case "close":
		return c.runDaemonClose(ctx, client, commandArgs)
	case "request":
		return c.runDaemonRequest(ctx, client, commandArgs)
	default:
		c.writeDaemonUsage(c.stderr)
		return fmt.Errorf("%w: unknown daemon command %q", ErrDaemonUsage, command)
	}
}

func (c *CLI) runPersistent(ctx context.Context) error {
	opts, err := parsePersistentArgs(c.args)
	if err != nil {
		c.writePersistentUsage(c.stderr)
		return err
	}

	data, err := io.ReadAll(c.stdin)
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}

	config, err := ragentd.LoadConfig(opts.configPath, c.defaults)
	if err != nil {
		return err
	}
	if opts.listen == "" {
		opts.listen = config.ListenAddress
	}
	if opts.programName != "" {
		if _, ok := config.Applications[opts.programName]; !ok {
			return fmt.Errorf("unknown program %q", opts.programName)
		}
	}

	client, err := ragentd.NewClient(
		ragentd.WithAddress(opts.listen),
		ragentd.WithClientTimeout(opts.timeout),
		ragentd.WithInsecureSkipVerify(opts.insecureSkipVerify),
	)
	if err != nil {
		return err
	}

	req := ragentd.Request{
		Type:        "send",
		Session:     opts.resumeID,
		Target:      opts.target,
		Application: opts.programName,
		Text:        string(data),
	}
	resp, callErr := client.Do(ctx, req)
	out, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(c.stdout, string(out)); err != nil {
		return err
	}
	return callErr
}

func (c *CLI) runDaemonSend(ctx context.Context, client *ragentd.Client, args []string) error {
	var session string
	fs := flag.NewFlagSet("ragent daemon send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&session, "session", "", "remote tmux session name")
	if err := fs.Parse(args); err != nil {
		c.writeDaemonUsage(c.stderr)
		return err
	}

	text := strings.Join(fs.Args(), " ")
	if text == "" {
		data, err := io.ReadAll(c.stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		text = string(data)
	}
	resp, err := client.Do(ctx, ragentd.Request{
		Type:    "send",
		Session: session,
		Text:    text,
	})
	if err != nil {
		if resp.Text != "" {
			_, _ = io.WriteString(c.stdout, resp.Text)
		}
		return err
	}
	_, err = io.WriteString(c.stdout, resp.Text)
	return err
}

func (c *CLI) runDaemonList(ctx context.Context, client *ragentd.Client, args []string) error {
	fs := flag.NewFlagSet("ragent daemon list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		c.writeDaemonUsage(c.stderr)
		return err
	}
	if fs.NArg() != 0 {
		c.writeDaemonUsage(c.stderr)
		return ErrDaemonUsage
	}

	resp, err := client.Do(ctx, ragentd.Request{Type: "list"})
	if err != nil {
		return err
	}
	for _, session := range resp.Sessions {
		if _, err := fmt.Fprintf(c.stdout, "%s\t%s\n", session.ID, session.Target); err != nil {
			return err
		}
	}
	return nil
}

func (c *CLI) runDaemonClose(ctx context.Context, client *ragentd.Client, args []string) error {
	var session string
	fs := flag.NewFlagSet("ragent daemon close", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&session, "session", "", "remote tmux session name")
	if err := fs.Parse(args); err != nil {
		c.writeDaemonUsage(c.stderr)
		return err
	}
	if fs.NArg() != 0 {
		c.writeDaemonUsage(c.stderr)
		return ErrDaemonUsage
	}

	_, err := client.Do(ctx, ragentd.Request{Type: "close", Session: session})
	return err
}

func (c *CLI) runDaemonRequest(ctx context.Context, client *ragentd.Client, args []string) error {
	var payload []byte
	switch len(args) {
	case 0:
		data, err := io.ReadAll(c.stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		payload = data
	case 1:
		payload = []byte(args[0])
	default:
		c.writeDaemonUsage(c.stderr)
		return ErrDaemonUsage
	}

	var req ragentd.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		return fmt.Errorf("parse daemon request JSON: %w", err)
	}
	resp, err := client.Do(ctx, req)
	data, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return marshalErr
	}
	if _, writeErr := fmt.Fprintln(c.stdout, string(data)); writeErr != nil {
		return writeErr
	}
	return err
}

type config struct {
	configPath          string
	noConfig            bool
	sshPath             string
	sshArgs             []string
	identityFiles       []string
	knownHostsPath      string
	insecureHostKey     bool
	connectTimeout      time.Duration
	tty                 bool
	sessionName         string
	remoteLogDir        string
	initialRequestDelay time.Duration
	responseIdleTimeout time.Duration
	commandTimeout      time.Duration
	noAutoConfirm       bool
	rawTTYOutput        bool
	readySignals        []agent.ReadySignal
	readySignalsSet     bool
	target              string
	program             string
	programArgs         []string
}

type persistentOptions struct {
	configPath         string
	listen             string
	timeout            time.Duration
	insecureSkipVerify bool
	resumeID           string
	target             string
	programName        string
}

func parsePersistentArgs(args []string) (persistentOptions, error) {
	opts := persistentOptions{
		timeout: ragentd.DefaultClientTimeout,
	}
	var positionals []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-p":
		case arg == "-r":
			i++
			if i >= len(args) {
				return opts, errors.New("missing value for -r")
			}
			opts.resumeID = args[i]
		case strings.HasPrefix(arg, "-r="):
			opts.resumeID = strings.TrimPrefix(arg, "-r=")
		case arg == "-config":
			i++
			if i >= len(args) {
				return opts, errors.New("missing value for -config")
			}
			opts.configPath = args[i]
		case strings.HasPrefix(arg, "-config="):
			opts.configPath = strings.TrimPrefix(arg, "-config=")
		case arg == "-listen":
			i++
			if i >= len(args) {
				return opts, errors.New("missing value for -listen")
			}
			opts.listen = args[i]
		case strings.HasPrefix(arg, "-listen="):
			opts.listen = strings.TrimPrefix(arg, "-listen=")
		case arg == "-timeout":
			i++
			if i >= len(args) {
				return opts, errors.New("missing value for -timeout")
			}
			duration, err := time.ParseDuration(args[i])
			if err != nil {
				return opts, fmt.Errorf("invalid -timeout duration %q: %w", args[i], err)
			}
			opts.timeout = duration
		case strings.HasPrefix(arg, "-timeout="):
			value := strings.TrimPrefix(arg, "-timeout=")
			duration, err := time.ParseDuration(value)
			if err != nil {
				return opts, fmt.Errorf("invalid -timeout duration %q: %w", value, err)
			}
			opts.timeout = duration
		case arg == "-insecure-skip-verify":
			opts.insecureSkipVerify = true
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown persistent flag %q", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if opts.resumeID == "" {
		if len(positionals) == 0 {
			return opts, errors.New("missing target or -r session")
		}
		target, programName, err := splitTargetProgram(positionals[0])
		if err != nil {
			return opts, err
		}
		opts.target = target
		opts.programName = programName
		if len(positionals) > 1 {
			return opts, errors.New("persistent mode uses target:application; command arguments are configured daemon-side")
		}
	} else if len(positionals) > 0 {
		return opts, errors.New("cannot use target with -r")
	}

	return opts, nil
}

func splitTargetProgram(value string) (string, string, error) {
	at := strings.LastIndex(value, "@")
	colon := strings.LastIndex(value, ":")
	if colon <= at {
		return value, "", nil
	}
	target := value[:colon]
	program := value[colon+1:]
	if target == "" {
		return "", "", errors.New("missing target before program")
	}
	if program == "" {
		return "", "", errors.New("missing program after target")
	}
	return target, program, nil
}

func (c *CLI) parse() (config, bool, error) {
	cfg, err := c.defaultConfig()
	if err != nil {
		return cfg, false, err
	}
	if hasHelpFlag(c.args) {
		return cfg, true, nil
	}

	cfg.configPath, cfg.noConfig = preparseConfig(c.args, cfg.configPath)
	if !cfg.noConfig {
		if err := c.loadConfigFile(&cfg); err != nil {
			return cfg, false, err
		}
	}

	var noTTY bool
	var autoConfirm bool
	var cleanTTYOutput bool
	sshArgs := stringList{values: cfg.sshArgs}
	identityFiles := stringList{values: cfg.identityFiles}

	fs := flag.NewFlagSet("ragent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.configPath, "config", cfg.configPath, "path to config file")
	fs.BoolVar(&cfg.noConfig, "no-config", cfg.noConfig, "do not read a config file")
	fs.StringVar(&cfg.sessionName, "session", cfg.sessionName, "remote tmux session name")
	fs.StringVar(&cfg.remoteLogDir, "remote-log-dir", cfg.remoteLogDir, "remote directory for tmux pipe logs")
	fs.StringVar(&cfg.knownHostsPath, "known-hosts", cfg.knownHostsPath, "known_hosts path; empty disables known_hosts loading")
	fs.BoolVar(&cfg.insecureHostKey, "insecure-host-key", cfg.insecureHostKey, "skip SSH host key verification")
	fs.DurationVar(&cfg.connectTimeout, "connect-timeout", cfg.connectTimeout, "SSH connection timeout")
	fs.DurationVar(&cfg.initialRequestDelay, "request-delay", cfg.initialRequestDelay, "startup delay before sending the request in TTY mode")
	fs.DurationVar(&cfg.responseIdleTimeout, "idle-timeout", cfg.responseIdleTimeout, "quiet period after output before returning; 0 waits for process exit")
	fs.DurationVar(&cfg.commandTimeout, "timeout", cfg.commandTimeout, "maximum time for the ssh command; 0 disables the limit")
	fs.BoolVar(&cfg.tty, "tty", cfg.tty, "request a remote pseudo-terminal")
	fs.BoolVar(&noTTY, "no-tty", false, "do not request a remote pseudo-terminal")
	fs.BoolVar(&cfg.noAutoConfirm, "no-auto-confirm", cfg.noAutoConfirm, "disable built-in responses for known startup prompts")
	fs.BoolVar(&autoConfirm, "auto-confirm", false, "enable built-in responses for known startup prompts")
	fs.BoolVar(&cfg.rawTTYOutput, "raw-tty-output", cfg.rawTTYOutput, "write raw TTY output instead of cleaned response text")
	fs.BoolVar(&cleanTTYOutput, "clean-tty-output", false, "clean TTY output before writing stdout")
	fs.Var(&sshArgs, "ssh-arg", "extra argument passed to ssh; repeat for multiple arguments")
	fs.Var(&identityFiles, "identity-file", "SSH private key path; repeat for multiple identities")

	if err := fs.Parse(c.args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, true, nil
		}
		return cfg, false, err
	}

	seen := seenFlags(fs)
	if seen["tty"] && seen["no-tty"] {
		return cfg, false, errors.New("cannot use both -tty and -no-tty")
	}
	if seen["auto-confirm"] && seen["no-auto-confirm"] {
		return cfg, false, errors.New("cannot use both -auto-confirm and -no-auto-confirm")
	}
	if seen["clean-tty-output"] && seen["raw-tty-output"] {
		return cfg, false, errors.New("cannot use both -clean-tty-output and -raw-tty-output")
	}
	if noTTY {
		cfg.tty = false
	}
	if autoConfirm {
		cfg.noAutoConfirm = false
	}
	if cleanTTYOutput {
		cfg.rawTTYOutput = false
	}

	remaining := fs.Args()
	switch {
	case len(remaining) == 0:
	case len(remaining) == 1:
		return cfg, false, ErrUsage
	default:
		cfg.target = remaining[0]
		cfg.program = remaining[1]
		cfg.programArgs = append([]string(nil), remaining[2:]...)
	}

	cfg.sshArgs = sshArgs.Values()
	cfg.identityFiles = identityFiles.Values()
	if cfg.target == "" || cfg.program == "" {
		return cfg, false, ErrUsage
	}

	return cfg, false, nil
}

func (c *CLI) writeUsage(writer io.Writer) {
	fmt.Fprintln(writer, "Usage:")
	fmt.Fprintln(writer, "  ragent [flags] user@host /path/to/program [program args...]")
	fmt.Fprintln(writer, "  ragent user@host:program -p")
	fmt.Fprintln(writer, "  ragent -r session-id -p")
	fmt.Fprintln(writer, "  ragent daemon [flags] serve|send|list|close|request")
	fmt.Fprintln(writer)
	fmt.Fprintln(writer, "Example:")
	fmt.Fprintln(writer, `  echo "What is the capital of Canada?" | ragent user@host:/path/to/program`)
	fmt.Fprintln(writer)
	fmt.Fprintln(writer, "Flags:")
	fmt.Fprintf(writer, "  -config string\n        path to config file (default %q)\n", defaultConfigPathForUsage())
	fmt.Fprintf(writer, "  -no-config\n        do not read a config file\n")
	fmt.Fprintf(writer, "  -session string\n        remote tmux session name (default %q)\n", agent.DefaultSessionName)
	fmt.Fprintf(writer, "  -remote-log-dir string\n        remote directory for tmux pipe logs (default %q)\n", agent.DefaultRemoteLogDir)
	fmt.Fprintf(writer, "  -identity-file string\n        SSH private key path; repeat for multiple identities\n")
	fmt.Fprintf(writer, "  -known-hosts string\n        known_hosts path; empty disables known_hosts loading\n")
	fmt.Fprintf(writer, "  -insecure-host-key\n        skip SSH host key verification\n")
	fmt.Fprintf(writer, "  -connect-timeout duration\n        SSH connection timeout\n")
	fmt.Fprintf(writer, "  -request-delay duration\n        startup delay before sending the request in TTY mode (default %s)\n", agent.DefaultInitialRequestDelay)
	fmt.Fprintf(writer, "  -idle-timeout duration\n        quiet period after output before returning; 0 waits for process exit (default %s)\n", agent.DefaultResponseIdleTimeout)
	fmt.Fprintf(writer, "  -timeout duration\n        maximum time for the ssh command; 0 disables the limit (default %s)\n", agent.DefaultCommandTimeout)
	fmt.Fprintf(writer, "  -tty\n        request a remote pseudo-terminal\n")
	fmt.Fprintf(writer, "  -no-tty\n        do not request a remote pseudo-terminal\n")
	fmt.Fprintf(writer, "  -auto-confirm\n        enable built-in responses for known startup prompts\n")
	fmt.Fprintf(writer, "  -no-auto-confirm\n        disable built-in responses for known startup prompts\n")
	fmt.Fprintf(writer, "  -clean-tty-output\n        clean TTY output before writing stdout\n")
	fmt.Fprintf(writer, "  -raw-tty-output\n        write raw TTY output instead of cleaned response text\n")
}

func (c *CLI) writePersistentUsage(writer io.Writer) {
	fmt.Fprintln(writer, "Usage:")
	fmt.Fprintln(writer, "  echo request | ragent user@host:program -p")
	fmt.Fprintln(writer, "  echo follow-up | ragent -r session-id -p")
	fmt.Fprintln(writer)
	fmt.Fprintln(writer, "Flags:")
	fmt.Fprintf(writer, "  -p\n        use persistent daemon-backed JSON mode\n")
	fmt.Fprintf(writer, "  -r string\n        resume an existing daemon session ID\n")
	fmt.Fprintf(writer, "  -config string\n        path to config file (default %q)\n", ragentd.DefaultConfigPath())
	fmt.Fprintf(writer, "  -listen string\n        ragent daemon HTTP(S) address (default from config or %q)\n", ragentd.DefaultListenAddress)
	fmt.Fprintf(writer, "  -tls-cert string\n        TLS certificate path\n")
	fmt.Fprintf(writer, "  -tls-key string\n        TLS private key path\n")
	fmt.Fprintf(writer, "  -state-dir string\n        daemon state directory\n")
	fmt.Fprintf(writer, "  -timeout duration\n        daemon request timeout (default %s)\n", ragentd.DefaultClientTimeout)
	fmt.Fprintf(writer, "  -insecure-skip-verify\n        skip TLS certificate verification\n")
}

func (c *CLI) writeDaemonUsage(writer io.Writer) {
	fmt.Fprintln(writer, "Usage:")
	fmt.Fprintln(writer, "  ragent daemon [flags] serve")
	fmt.Fprintln(writer, "  ragent daemon [flags] send [-session name] [text]")
	fmt.Fprintln(writer, "  ragent daemon [flags] list")
	fmt.Fprintln(writer, "  ragent daemon [flags] close [-session name]")
	fmt.Fprintln(writer, "  ragent daemon [flags] request [json]")
	fmt.Fprintln(writer)
	fmt.Fprintln(writer, "Flags:")
	fmt.Fprintf(writer, "  -config string\n        path to config file (default %q)\n", ragentd.DefaultConfigPath())
	fmt.Fprintf(writer, "  -listen string\n        ragent daemon HTTP(S) address (default from config or %q)\n", ragentd.DefaultListenAddress)
	fmt.Fprintf(writer, "  -timeout duration\n        daemon request timeout (default %s)\n", ragentd.DefaultClientTimeout)
	fmt.Fprintf(writer, "  -insecure-skip-verify\n        skip TLS certificate verification\n")
}

type stringList struct {
	values  []string
	changed bool
}

func (s *stringList) String() string {
	return strings.Join(s.values, ",")
}

func (s *stringList) Set(value string) error {
	if !s.changed {
		s.values = nil
		s.changed = true
	}
	s.values = append(s.values, value)
	return nil
}

func (s *stringList) Values() []string {
	return append([]string(nil), s.values...)
}
