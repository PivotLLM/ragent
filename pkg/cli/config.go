package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PivotLLM/ragent/pkg/agent"
	"github.com/PivotLLM/ragent/pkg/ragentd"
)

type fileConfig struct {
	ListenAddress   string                     `json:"listen"`
	StateDir        string                     `json:"state_dir"`
	SSHPath         string                     `json:"ssh_path"`
	SSHArgs         []string                   `json:"ssh_args"`
	IdentityFiles   []string                   `json:"identity_files"`
	KnownHosts      string                     `json:"known_hosts"`
	InsecureHostKey *bool                      `json:"insecure_host_key"`
	ConnectTimeout  string                     `json:"connect_timeout"`
	SessionName     string                     `json:"session"`
	RemoteLogDir    string                     `json:"remote_log_dir"`
	TTY             *bool                      `json:"tty"`
	RequestDelay    string                     `json:"request_delay"`
	IdleTimeout     string                     `json:"idle_timeout"`
	Timeout         string                     `json:"timeout"`
	AutoConfirm     *bool                      `json:"auto_confirm"`
	NoAutoConfirm   *bool                      `json:"no_auto_confirm"`
	CleanTTYOutput  *bool                      `json:"clean_tty_output"`
	RawTTYOutput    *bool                      `json:"raw_tty_output"`
	ReadySignals    []signal                   `json:"ready_signals"`
	Target          string                     `json:"target"`
	Program         string                     `json:"program"`
	ProgramArgs     []string                   `json:"program_args"`
	Applications    map[string]json.RawMessage `json:"applications"`
	Programs        map[string]json.RawMessage `json:"programs"`
}

type signal struct {
	Name     string   `json:"name"`
	Contains []string `json:"contains"`
}

func (c *CLI) defaultConfig() (config, error) {
	return config{
		configPath:          defaultConfigPath(),
		sshPath:             agent.DefaultSSHPath,
		sessionName:         agent.DefaultSessionName,
		remoteLogDir:        agent.DefaultRemoteLogDir,
		connectTimeout:      agent.DefaultConnectTimeout,
		tty:                 agent.DefaultTTY,
		initialRequestDelay: agent.DefaultInitialRequestDelay,
		responseIdleTimeout: agent.DefaultResponseIdleTimeout,
		commandTimeout:      agent.DefaultCommandTimeout,
	}, nil
}

func (c *CLI) loadConfigFile(cfg *config) error {
	if cfg.configPath == "" {
		return nil
	}

	data, err := os.ReadFile(cfg.configPath)
	if errors.Is(err, os.ErrNotExist) {
		if err := ragentd.WriteDefaultConfig(cfg.configPath, c.defaults); err != nil {
			return err
		}
		data, err = os.ReadFile(cfg.configPath)
	}
	if err != nil {
		return fmt.Errorf("read config %s: %w", cfg.configPath, err)
	}

	var file fileConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return fmt.Errorf("parse config %s: %w", cfg.configPath, err)
	}

	return applyFileConfig(cfg, file, cfg.configPath)
}

func applyFileConfig(cfg *config, file fileConfig, path string) error {
	if file.SSHPath != "" {
		cfg.sshPath = file.SSHPath
	}
	if file.SSHArgs != nil {
		cfg.sshArgs = append([]string(nil), file.SSHArgs...)
	}
	if file.IdentityFiles != nil {
		cfg.identityFiles = append([]string(nil), file.IdentityFiles...)
	}
	if file.KnownHosts != "" {
		cfg.knownHostsPath = file.KnownHosts
	}
	if file.InsecureHostKey != nil {
		cfg.insecureHostKey = *file.InsecureHostKey
	}
	if file.ConnectTimeout != "" {
		duration, err := parseConfigDuration(path, "connect_timeout", file.ConnectTimeout)
		if err != nil {
			return err
		}
		cfg.connectTimeout = duration
	}
	if file.SessionName != "" {
		cfg.sessionName = file.SessionName
	}
	if file.RemoteLogDir != "" {
		cfg.remoteLogDir = file.RemoteLogDir
	}
	if file.TTY != nil {
		cfg.tty = *file.TTY
	}
	if file.RequestDelay != "" {
		duration, err := parseConfigDuration(path, "request_delay", file.RequestDelay)
		if err != nil {
			return err
		}
		cfg.initialRequestDelay = duration
	}
	if file.IdleTimeout != "" {
		duration, err := parseConfigDuration(path, "idle_timeout", file.IdleTimeout)
		if err != nil {
			return err
		}
		cfg.responseIdleTimeout = duration
	}
	if file.Timeout != "" {
		duration, err := parseConfigDuration(path, "timeout", file.Timeout)
		if err != nil {
			return err
		}
		cfg.commandTimeout = duration
	}

	if file.AutoConfirm != nil && file.NoAutoConfirm != nil {
		return fmt.Errorf("parse config %s: cannot use both auto_confirm and no_auto_confirm", path)
	}
	if file.AutoConfirm != nil {
		cfg.noAutoConfirm = !*file.AutoConfirm
	}
	if file.NoAutoConfirm != nil {
		cfg.noAutoConfirm = *file.NoAutoConfirm
	}

	if file.CleanTTYOutput != nil && file.RawTTYOutput != nil {
		return fmt.Errorf("parse config %s: cannot use both clean_tty_output and raw_tty_output", path)
	}
	if file.CleanTTYOutput != nil {
		cfg.rawTTYOutput = !*file.CleanTTYOutput
	}
	if file.RawTTYOutput != nil {
		cfg.rawTTYOutput = *file.RawTTYOutput
	}
	if file.ReadySignals != nil {
		cfg.readySignalsSet = true
		cfg.readySignals = make([]agent.ReadySignal, 0, len(file.ReadySignals))
		for index, signal := range file.ReadySignals {
			if len(signal.Contains) == 0 {
				return fmt.Errorf("parse config %s: ready_signals[%d].contains cannot be empty", path, index)
			}
			cfg.readySignals = append(cfg.readySignals, agent.ReadySignal{
				Name:     signal.Name,
				Contains: append([]string(nil), signal.Contains...),
			})
		}
	}

	if file.Target != "" {
		cfg.target = file.Target
	}
	if file.Program != "" {
		cfg.program = file.Program
	}
	if file.ProgramArgs != nil {
		cfg.programArgs = append([]string(nil), file.ProgramArgs...)
	}

	return nil
}

func parseConfigDuration(path string, name string, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse config %s: invalid %s duration %q: %w", path, name, value, err)
	}
	return duration, nil
}

func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".ragent"
	}
	return filepath.Join(home, ".ragent")
}

func defaultConfigPathForUsage() string {
	path := defaultConfigPath()
	if path == ".ragent" {
		return "~/.ragent"
	}
	return path
}

func preparseConfig(args []string, defaultPath string) (string, bool) {
	path := defaultPath
	var noConfig bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-config" || arg == "--config":
			if i+1 < len(args) {
				path = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "-config="):
			path = strings.TrimPrefix(arg, "-config=")
		case strings.HasPrefix(arg, "--config="):
			path = strings.TrimPrefix(arg, "--config=")
		case arg == "-no-config" || arg == "--no-config":
			noConfig = true
		}
	}

	return path, noConfig
}

func seenFlags(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		seen[f.Name] = true
	})
	return seen
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" || arg == "-help" {
			return true
		}
	}
	return false
}

func hasArg(args []string, value string) bool {
	for _, arg := range args {
		if arg == value {
			return true
		}
	}
	return false
}
