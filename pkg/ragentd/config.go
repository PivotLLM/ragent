package ragentd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PivotLLM/ragent/pkg/agent"
)

const DefaultListenAddress = "https://127.0.0.1:7727"

type Config struct {
	ListenAddress       string
	StateDir            string
	TLSCertPath         string
	TLSKeyPath          string
	Target              string
	Program             string
	ProgramArgs         []string
	Applications        map[string]ApplicationConfig
	PromptResponses     []PromptResponseConfig
	ReadySignals        []ReadySignalConfig
	IdentityFiles       []string
	KnownHostsPath      string
	InsecureHostKey     bool
	ConnectTimeout      time.Duration
	SessionName         string
	RemoteLogDir        string
	TTY                 bool
	InitialRequestDelay time.Duration
	ResponseIdleTimeout time.Duration
	CommandTimeout      time.Duration
	NoAutoConfirm       bool
	RawTTYOutput        bool
}

type fileConfig struct {
	ListenAddress   string                       `json:"listen,omitempty"`
	StateDir        string                       `json:"state_dir,omitempty"`
	TLSCertPath     string                       `json:"tls_cert,omitempty"`
	TLSKeyPath      string                       `json:"tls_key,omitempty"`
	Target          string                       `json:"target,omitempty"`
	Program         string                       `json:"program,omitempty"`
	ProgramArgs     []string                     `json:"program_args,omitempty"`
	Applications    map[string]ApplicationConfig `json:"applications,omitempty"`
	Programs        map[string]ApplicationConfig `json:"programs,omitempty"`
	PromptResponses []PromptResponseConfig       `json:"prompt_responses,omitempty"`
	ReadySignals    []ReadySignalConfig          `json:"ready_signals,omitempty"`
	IdentityFiles   []string                     `json:"identity_files,omitempty"`
	KnownHosts      string                       `json:"known_hosts,omitempty"`
	InsecureHostKey *bool                        `json:"insecure_host_key,omitempty"`
	ConnectTimeout  string                       `json:"connect_timeout,omitempty"`
	SessionName     string                       `json:"session,omitempty"`
	RemoteLogDir    string                       `json:"remote_log_dir,omitempty"`
	TTY             *bool                        `json:"tty,omitempty"`
	RequestDelay    string                       `json:"request_delay,omitempty"`
	IdleTimeout     string                       `json:"idle_timeout,omitempty"`
	Timeout         string                       `json:"timeout,omitempty"`
	AutoConfirm     *bool                        `json:"auto_confirm,omitempty"`
	NoAutoConfirm   *bool                        `json:"no_auto_confirm,omitempty"`
	CleanTTYOutput  *bool                        `json:"clean_tty_output,omitempty"`
	RawTTYOutput    *bool                        `json:"raw_tty_output,omitempty"`
}

type PromptResponseConfig struct {
	Name             string   `json:"name,omitempty"`
	Contains         []string `json:"contains"`
	Response         string   `json:"response"`
	SendRequestAfter bool     `json:"send_request_after,omitempty"`
}

type ReadySignalConfig struct {
	Name     string   `json:"name,omitempty"`
	Contains []string `json:"contains"`
}

func DefaultConfig(defaults ...Defaults) Config {
	resolved := resolveDefaults(defaults...)
	return Config{
		ListenAddress:       DefaultListenAddress,
		StateDir:            DefaultStateDir(),
		SessionName:         agent.DefaultSessionName,
		RemoteLogDir:        agent.DefaultRemoteLogDir,
		TTY:                 agent.DefaultTTY,
		ConnectTimeout:      agent.DefaultConnectTimeout,
		InitialRequestDelay: agent.DefaultInitialRequestDelay,
		ResponseIdleTimeout: agent.DefaultResponseIdleTimeout,
		CommandTimeout:      agent.DefaultCommandTimeout,
		Applications:        copyApplications(resolved.Applications),
		PromptResponses:     append([]PromptResponseConfig(nil), resolved.PromptResponses...),
		ReadySignals:        append([]ReadySignalConfig(nil), resolved.ReadySignals...),
	}
}

func LoadConfig(path string, defaults ...Defaults) (Config, error) {
	resolved := resolveDefaults(defaults...)
	cfg := DefaultConfig(resolved)
	pathFromEnv := false
	if path == "" {
		if envPath := os.Getenv("RAGENT_CONFIG"); envPath != "" {
			path = envPath
			pathFromEnv = true
		} else {
			path = DefaultConfigPath()
		}
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if pathFromEnv {
			return cfg, fmt.Errorf("read config %s: %w", path, err)
		}
		if hasEnvConfig() {
			if err := applyEnvConfig(&cfg); err != nil {
				return cfg, err
			}
			return cfg, nil
		}
		if err := WriteDefaultConfig(path, resolved); err != nil {
			return cfg, err
		}
		data = DefaultConfigFile(resolved)
		err = nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}

	var file fileConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := applyFileConfig(&cfg, file, path); err != nil {
		return cfg, err
	}
	if err := applyEnvConfig(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func WriteDefaultConfig(path string, defaults ...Defaults) error {
	resolved := resolveDefaults(defaults...)
	if path == "" {
		path = DefaultConfigPath()
	}
	dir := filepath.Dir(path)
	if dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("create config dir %s: %w", dir, err)
		}
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create default config %s: %w", path, err)
	}
	defer file.Close()
	if _, err := file.Write(DefaultConfigFile(resolved)); err != nil {
		return fmt.Errorf("write default config %s: %w", path, err)
	}
	return nil
}

func ListApplications(path string, defaults ...Defaults) (map[string]ApplicationConfig, error) {
	cfg, err := LoadConfig(path, defaults...)
	if err != nil {
		return nil, err
	}
	return copyApplications(cfg.Applications), nil
}

func AddApplication(path string, name string, application ApplicationConfig, defaults ...Defaults) error {
	if name == "" {
		return errors.New("missing application name")
	}
	cfg, file, configPath, err := loadFileForUpdate(path, defaults...)
	if err != nil {
		return err
	}
	applications := copyApplications(cfg.Applications)
	if applications == nil {
		applications = make(map[string]ApplicationConfig)
	}
	application.Args = append([]string(nil), application.Args...)
	applications[name] = application
	file.Applications = applications
	file.Programs = nil
	return writeFileConfig(configPath, file)
}

func RemoveApplication(path string, name string, defaults ...Defaults) error {
	if name == "" {
		return errors.New("missing application name")
	}
	cfg, file, configPath, err := loadFileForUpdate(path, defaults...)
	if err != nil {
		return err
	}
	applications := copyApplications(cfg.Applications)
	delete(applications, name)
	file.Applications = applications
	file.Programs = nil
	return writeFileConfig(configPath, file)
}

func loadFileForUpdate(path string, defaults ...Defaults) (Config, fileConfig, string, error) {
	cfg, err := LoadConfig(path, defaults...)
	if err != nil {
		return cfg, fileConfig{}, path, err
	}
	if path == "" {
		path = DefaultConfigPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fileConfig{}, path, fmt.Errorf("read config %s: %w", path, err)
	}
	var file fileConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return cfg, fileConfig{}, path, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, file, path, nil
}

func writeFileConfig(path string, file fileConfig) error {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0600)
}

func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".ragent"
	}
	return filepath.Join(home, ".ragent")
}

func DefaultStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".ragent-state"
	}
	return filepath.Join(home, ".local", "state", "ragent")
}

func hasEnvConfig() bool {
	for _, name := range []string{
		"RAGENT_LISTEN",
		"RAGENT_TLS_CERT",
		"RAGENT_TLS_KEY",
		"RAGENT_STATE_DIR",
		"RAGENT_APPLICATIONS",
	} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

func applyEnvConfig(cfg *Config) error {
	if value := os.Getenv("RAGENT_LISTEN"); value != "" {
		cfg.ListenAddress = value
	}
	if value := os.Getenv("RAGENT_TLS_CERT"); value != "" {
		cfg.TLSCertPath = value
	}
	if value := os.Getenv("RAGENT_TLS_KEY"); value != "" {
		cfg.TLSKeyPath = value
	}
	if value := os.Getenv("RAGENT_STATE_DIR"); value != "" {
		cfg.StateDir = value
	}
	if value := os.Getenv("RAGENT_APPLICATIONS"); value != "" {
		applications, err := parseApplicationsEnv(value)
		if err != nil {
			return err
		}
		cfg.Applications = applications
	}
	return nil
}

func parseApplicationsEnv(value string) (map[string]ApplicationConfig, error) {
	applications := make(map[string]ApplicationConfig)
	for _, entry := range splitConfigEntries(value) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, commandLine, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, fmt.Errorf("parse RAGENT_APPLICATIONS: missing '=' in %q", entry)
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("parse RAGENT_APPLICATIONS: missing application name in %q", entry)
		}
		parts, err := splitShellFields(strings.TrimSpace(commandLine))
		if err != nil {
			return nil, fmt.Errorf("parse RAGENT_APPLICATIONS %s: %w", name, err)
		}
		if len(parts) == 0 {
			return nil, fmt.Errorf("parse RAGENT_APPLICATIONS %s: missing command", name)
		}
		applications[name] = ApplicationConfig{
			Command: parts[0],
			Args:    append([]string(nil), parts[1:]...),
		}
	}
	return applications, nil
}

func splitConfigEntries(value string) []string {
	var entries []string
	var current strings.Builder
	var quote rune
	var escaped bool
	for _, r := range value {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
		case r == '\\':
			current.WriteRune(r)
			escaped = true
		case quote != 0:
			current.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			current.WriteRune(r)
			quote = r
		case r == ';':
			entries = append(entries, current.String())
			current.Reset()
		default:
			current.WriteRune(r)
		}
	}
	entries = append(entries, current.String())
	return entries
}

func splitShellFields(value string) ([]string, error) {
	var fields []string
	var current strings.Builder
	var quote rune
	var escaped bool
	var inField bool
	for _, r := range value {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
			inField = true
		case r == '\\':
			escaped = true
			inField = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
			inField = true
		case r == '\'' || r == '"':
			quote = r
			inField = true
		case r == ' ' || r == '\t' || r == '\n':
			if inField {
				fields = append(fields, current.String())
				current.Reset()
				inField = false
			}
		default:
			current.WriteRune(r)
			inField = true
		}
	}
	if escaped {
		return nil, errors.New("trailing escape")
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inField {
		fields = append(fields, current.String())
	}
	return fields, nil
}

func applyFileConfig(cfg *Config, file fileConfig, path string) error {
	if file.ListenAddress != "" {
		cfg.ListenAddress = file.ListenAddress
	}
	if file.StateDir != "" {
		cfg.StateDir = file.StateDir
	}
	if file.TLSCertPath != "" {
		cfg.TLSCertPath = file.TLSCertPath
	}
	if file.TLSKeyPath != "" {
		cfg.TLSKeyPath = file.TLSKeyPath
	}
	if file.Target != "" {
		cfg.Target = file.Target
	}
	if file.Program != "" {
		cfg.Program = file.Program
	}
	if file.ProgramArgs != nil {
		cfg.ProgramArgs = append([]string(nil), file.ProgramArgs...)
	}
	if file.Applications != nil {
		cfg.Applications = copyApplications(file.Applications)
	}
	if file.Programs != nil {
		cfg.Applications = copyApplications(file.Programs)
	}
	if file.PromptResponses != nil {
		cfg.PromptResponses = append([]PromptResponseConfig(nil), file.PromptResponses...)
	}
	if file.ReadySignals != nil {
		cfg.ReadySignals = append([]ReadySignalConfig(nil), file.ReadySignals...)
	}
	if file.IdentityFiles != nil {
		cfg.IdentityFiles = append([]string(nil), file.IdentityFiles...)
	}
	if file.KnownHosts != "" {
		cfg.KnownHostsPath = file.KnownHosts
	}
	if file.InsecureHostKey != nil {
		cfg.InsecureHostKey = *file.InsecureHostKey
	}
	if file.ConnectTimeout != "" {
		duration, err := parseDuration(path, "connect_timeout", file.ConnectTimeout)
		if err != nil {
			return err
		}
		cfg.ConnectTimeout = duration
	}
	if file.SessionName != "" {
		cfg.SessionName = file.SessionName
	}
	if file.RemoteLogDir != "" {
		cfg.RemoteLogDir = file.RemoteLogDir
	}
	if file.TTY != nil {
		cfg.TTY = *file.TTY
	}
	if file.RequestDelay != "" {
		duration, err := parseDuration(path, "request_delay", file.RequestDelay)
		if err != nil {
			return err
		}
		cfg.InitialRequestDelay = duration
	}
	if file.IdleTimeout != "" {
		duration, err := parseDuration(path, "idle_timeout", file.IdleTimeout)
		if err != nil {
			return err
		}
		cfg.ResponseIdleTimeout = duration
	}
	if file.Timeout != "" {
		duration, err := parseDuration(path, "timeout", file.Timeout)
		if err != nil {
			return err
		}
		cfg.CommandTimeout = duration
	}
	if file.AutoConfirm != nil && file.NoAutoConfirm != nil {
		return fmt.Errorf("parse config %s: cannot use both auto_confirm and no_auto_confirm", path)
	}
	if file.AutoConfirm != nil {
		cfg.NoAutoConfirm = !*file.AutoConfirm
	}
	if file.NoAutoConfirm != nil {
		cfg.NoAutoConfirm = *file.NoAutoConfirm
	}
	if file.CleanTTYOutput != nil && file.RawTTYOutput != nil {
		return fmt.Errorf("parse config %s: cannot use both clean_tty_output and raw_tty_output", path)
	}
	if file.CleanTTYOutput != nil {
		cfg.RawTTYOutput = !*file.CleanTTYOutput
	}
	if file.RawTTYOutput != nil {
		cfg.RawTTYOutput = *file.RawTTYOutput
	}
	return nil
}

func resolveDefaults(defaults ...Defaults) Defaults {
	if len(defaults) == 0 {
		return Defaults{}
	}
	return defaults[0]
}

func copyApplications(applications map[string]ApplicationConfig) map[string]ApplicationConfig {
	if applications == nil {
		return nil
	}
	out := make(map[string]ApplicationConfig, len(applications))
	for name, application := range applications {
		application.Args = append([]string(nil), application.Args...)
		out[name] = application
	}
	return out
}

func parseDuration(path string, name string, value string) (time.Duration, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse config %s: invalid %s duration %q: %w", path, name, value, err)
	}
	return duration, nil
}
