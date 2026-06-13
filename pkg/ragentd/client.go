package ragentd

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultClientTimeout = 30 * time.Second

type Client struct {
	address    string
	timeout    time.Duration
	httpClient *http.Client
	defaults   Defaults
}

type ClientOption func(*Client) error

type SendOptions struct {
	Session     string
	Target      string
	Application string
	Program     string
	ProgramArgs []string
	Text        string
}

func NewClient(options ...ClientOption) (*Client, error) {
	c := &Client{
		address: DefaultListenAddress,
		timeout: DefaultClientTimeout,
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(c); err != nil {
			return nil, err
		}
	}
	address, err := normalizeClientAddress(c.address)
	if err != nil {
		return nil, err
	}
	c.address = address
	if c.httpClient == nil {
		c.httpClient = &http.Client{}
	}
	return c, nil
}

func WithAddress(address string) ClientOption {
	return func(c *Client) error {
		if address != "" {
			c.address = address
		}
		return nil
	}
}

func WithClientTimeout(timeout time.Duration) ClientOption {
	return func(c *Client) error {
		c.timeout = timeout
		return nil
	}
}

func WithInsecureSkipVerify(enabled bool) ClientOption {
	return func(c *Client) error {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if enabled {
			transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		}
		c.httpClient = &http.Client{Transport: transport}
		return nil
	}
}

func WithDefaults(defaults Defaults) ClientOption {
	return func(c *Client) error {
		c.defaults = defaults
		return nil
	}
}

func (c *Client) Do(ctx context.Context, req Request) (Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	data, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("marshal ragent request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address, bytes.NewReader(data))
	if err != nil {
		return Response{}, fmt.Errorf("create ragent request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return Response{}, fmt.Errorf("call ragent daemon %s: %w", c.address, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, fmt.Errorf("read ragent response: %w", err)
	}
	var out Response
	if err := json.Unmarshal(body, &out); err != nil {
		return Response{}, fmt.Errorf("read ragentd response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 || out.Type == "error" {
		if out.Error == "" {
			out.Error = resp.Status
		}
		return out, fmt.Errorf("ragentd: %s", out.Error)
	}
	return out, nil
}

func (c *Client) Start(ctx context.Context, target string, application string, text string) (Response, error) {
	return c.Send(ctx, SendOptions{
		Target:      target,
		Application: application,
		Text:        text,
	})
}

func (c *Client) Resume(ctx context.Context, session string, text string) (Response, error) {
	return c.Send(ctx, SendOptions{
		Session: session,
		Text:    text,
	})
}

func (c *Client) Send(ctx context.Context, options SendOptions) (Response, error) {
	return c.Do(ctx, Request{
		Type:        "send",
		Session:     options.Session,
		Target:      options.Target,
		Application: options.Application,
		Program:     options.Program,
		ProgramArgs: append([]string(nil), options.ProgramArgs...),
		Text:        options.Text,
	})
}

func (c *Client) List(ctx context.Context) ([]SessionRecord, error) {
	resp, err := c.Do(ctx, Request{Type: "list"})
	if err != nil {
		return nil, err
	}
	return resp.Sessions, nil
}

func (c *Client) Close(ctx context.Context, session string) (Response, error) {
	return c.Do(ctx, Request{
		Type:    "close",
		Session: session,
	})
}

func (c *Client) ListApplications(path string) (map[string]ApplicationConfig, error) {
	return ListApplications(path, c.defaults)
}

func (c *Client) AddApplication(path string, name string, application ApplicationConfig) error {
	return AddApplication(path, name, application, c.defaults)
}

func (c *Client) RemoveApplication(path string, name string) error {
	return RemoveApplication(path, name, c.defaults)
}

func normalizeClientAddress(address string) (string, error) {
	if address == "" {
		address = DefaultListenAddress
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return "", fmt.Errorf("parse ragent address %q: %w", address, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("unsupported ragent address scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("ragent address %q is missing host", address)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = "/v1/request"
	}
	return parsed.String(), nil
}
