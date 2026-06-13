package ragent

import (
	"time"

	"github.com/PivotLLM/ragent/pkg/ragentd"
)

const (
	DefaultListenAddress = ragentd.DefaultListenAddress
	DefaultClientTimeout = ragentd.DefaultClientTimeout
)

type Client = ragentd.Client
type ClientOption = ragentd.ClientOption
type Config = ragentd.Config
type Defaults = ragentd.Defaults
type ApplicationConfig = ragentd.ApplicationConfig
type Response = ragentd.Response
type SendOptions = ragentd.SendOptions
type Session = ragentd.SessionRecord

func NewClient(options ...ClientOption) (*Client, error) {
	return ragentd.NewClient(options...)
}

func WithAddress(address string) ClientOption {
	return ragentd.WithAddress(address)
}

func WithClientTimeout(timeout time.Duration) ClientOption {
	return ragentd.WithClientTimeout(timeout)
}

func WithInsecureSkipVerify(enabled bool) ClientOption {
	return ragentd.WithInsecureSkipVerify(enabled)
}

func WithDefaults(defaults Defaults) ClientOption {
	return ragentd.WithDefaults(defaults)
}

func LoadConfig(path string, defaults ...Defaults) (Config, error) {
	return ragentd.LoadConfig(path, defaults...)
}

func DefaultConfig(defaults ...Defaults) Config {
	return ragentd.DefaultConfig(defaults...)
}

func DefaultConfigPath() string {
	return ragentd.DefaultConfigPath()
}

func ListApplications(path string, defaults ...Defaults) (map[string]ApplicationConfig, error) {
	return ragentd.ListApplications(path, defaults...)
}

func AddApplication(path string, name string, application ApplicationConfig, defaults ...Defaults) error {
	return ragentd.AddApplication(path, name, application, defaults...)
}

func RemoveApplication(path string, name string, defaults ...Defaults) error {
	return ragentd.RemoveApplication(path, name, defaults...)
}
