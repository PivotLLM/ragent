package ragentd

import "encoding/json"

type ApplicationConfig struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

type ProgramConfig = ApplicationConfig

type Defaults struct {
	Applications    map[string]ApplicationConfig
	PromptResponses []PromptResponseConfig
	ReadySignals    []ReadySignalConfig
}

func DefaultConfigFile(defaults Defaults) []byte {
	type defaultFile struct {
		ListenAddress   string                       `json:"listen"`
		StateDir        string                       `json:"state_dir"`
		RemoteLogDir    string                       `json:"remote_log_dir"`
		Applications    map[string]ApplicationConfig `json:"applications,omitempty"`
		PromptResponses []PromptResponseConfig       `json:"prompt_responses,omitempty"`
		ReadySignals    []ReadySignalConfig          `json:"ready_signals,omitempty"`
		ConnectTimeout  string                       `json:"connect_timeout"`
		Timeout         string                       `json:"timeout"`
		IdleTimeout     string                       `json:"idle_timeout"`
		RequestDelay    string                       `json:"request_delay"`
		TTY             bool                         `json:"tty"`
		AutoConfirm     bool                         `json:"auto_confirm"`
		CleanTTYOutput  bool                         `json:"clean_tty_output"`
	}

	config := defaultFile{
		ListenAddress:   DefaultListenAddress,
		StateDir:        DefaultStateDir(),
		RemoteLogDir:    DefaultConfig().RemoteLogDir,
		Applications:    copyApplications(defaults.Applications),
		PromptResponses: append([]PromptResponseConfig(nil), defaults.PromptResponses...),
		ReadySignals:    append([]ReadySignalConfig(nil), defaults.ReadySignals...),
		ConnectTimeout:  "15s",
		Timeout:         "10m",
		IdleTimeout:     "5s",
		RequestDelay:    "750ms",
		TTY:             true,
		AutoConfirm:     true,
		CleanTTYOutput:  true,
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(data, '\n')
}
