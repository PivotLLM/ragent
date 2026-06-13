package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	xagent "golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	DefaultPort           = "22"
	DefaultConnectTimeout = 15 * time.Second
)

type Client struct {
	target         string
	user           string
	host           string
	port           string
	identityFiles  []string
	knownHostsPath string
	insecure       bool
	connectTimeout time.Duration
}

type Option func(*Client) error

type Result struct {
	Stdout []byte
	Stderr []byte
}

func New(target string, options ...Option) (*Client, error) {
	c := &Client{
		target:         target,
		port:           DefaultPort,
		knownHostsPath: defaultKnownHostsPath(),
		connectTimeout: DefaultConnectTimeout,
	}

	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(c); err != nil {
			return nil, err
		}
	}

	user, host, port, err := parseTarget(target)
	if err != nil {
		return nil, err
	}
	if c.user == "" {
		c.user = user
	}
	c.host = host
	if port != "" {
		c.port = port
	}
	if c.user == "" {
		c.user = os.Getenv("USER")
	}
	if c.user == "" {
		return nil, errors.New("missing ssh user")
	}
	if c.host == "" {
		return nil, errors.New("missing ssh host")
	}
	if c.connectTimeout < 0 {
		return nil, errors.New("connect timeout cannot be negative")
	}

	return c, nil
}

func WithUser(user string) Option {
	return func(c *Client) error {
		c.user = user
		return nil
	}
}

func WithIdentityFiles(paths ...string) Option {
	return func(c *Client) error {
		c.identityFiles = append([]string(nil), paths...)
		return nil
	}
}

func WithKnownHostsPath(path string) Option {
	return func(c *Client) error {
		c.knownHostsPath = path
		return nil
	}
}

func WithInsecureHostKey(enabled bool) Option {
	return func(c *Client) error {
		c.insecure = enabled
		return nil
	}
}

func WithConnectTimeout(timeout time.Duration) Option {
	return func(c *Client) error {
		c.connectTimeout = timeout
		return nil
	}
}

func (c *Client) Run(ctx context.Context, command string) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	client, err := c.dial(ctx)
	if err != nil {
		return Result{}, err
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return Result{}, fmt.Errorf("create ssh session: %w", err)
	}
	defer session.Close()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	errC := make(chan error, 1)
	go func() {
		errC <- session.Run(command)
	}()

	select {
	case err := <-errC:
		result := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
		if err != nil {
			return result, fmt.Errorf("run remote command: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return result, nil
	case <-ctx.Done():
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		<-errC
		return Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, ctx.Err()
	}
}

func (c *Client) dial(ctx context.Context) (*ssh.Client, error) {
	config, err := c.clientConfig()
	if err != nil {
		return nil, err
	}

	timeout := c.connectTimeout
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if timeout == 0 || remaining < timeout {
			timeout = remaining
		}
	}

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(c.host, c.port))
	if err != nil {
		return nil, fmt.Errorf("dial ssh %s: %w", c.target, err)
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(conn, net.JoinHostPort(c.host, c.port), config)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("handshake ssh %s: %w", c.target, err)
	}

	return ssh.NewClient(sshConn, chans, reqs), nil
}

func (c *Client) clientConfig() (*ssh.ClientConfig, error) {
	auth, err := c.authMethods()
	if err != nil {
		return nil, err
	}
	if len(auth) == 0 {
		return nil, errors.New("no ssh authentication methods available")
	}

	hostKeyCallback, err := c.hostKeyCallback()
	if err != nil {
		return nil, err
	}

	return &ssh.ClientConfig{
		User:            c.user,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		Timeout:         c.connectTimeout,
	}, nil
}

func (c *Client) authMethods() ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod

	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		conn, err := net.Dial("unix", sock)
		if err == nil {
			methods = append(methods, ssh.PublicKeysCallback(xagent.NewClient(conn).Signers))
		}
	}

	files := c.identityFiles
	if len(files) == 0 {
		files = defaultIdentityFiles()
	}
	for _, path := range files {
		signer, err := signerFromFile(path)
		if err != nil {
			continue
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	return methods, nil
}

func (c *Client) hostKeyCallback() (ssh.HostKeyCallback, error) {
	if c.insecure {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	if c.knownHostsPath == "" {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	if _, err := os.Stat(c.knownHostsPath); errors.Is(err, os.ErrNotExist) {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	callback, err := knownhosts.New(c.knownHostsPath)
	if err != nil {
		return nil, fmt.Errorf("load known_hosts %s: %w", c.knownHostsPath, err)
	}
	return callback, nil
}

func parseTarget(target string) (string, string, string, error) {
	userHost := target
	var user string
	if before, after, ok := strings.Cut(target, "@"); ok {
		user = before
		userHost = after
	}

	host := userHost
	var port string
	if h, p, err := net.SplitHostPort(userHost); err == nil {
		host = h
		port = p
	} else if strings.Count(userHost, ":") == 1 {
		h, p, _ := strings.Cut(userHost, ":")
		if _, err := strconv.Atoi(p); err == nil {
			host = h
			port = p
		}
	}

	if host == "" {
		return "", "", "", errors.New("missing host in ssh target")
	}
	return user, host, port, nil
}

func signerFromFile(path string) (ssh.Signer, error) {
	data, err := os.ReadFile(expandHome(path))
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(data)
}

func defaultKnownHostsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "known_hosts")
}

func defaultIdentityFiles() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	names := []string{"id_ed25519", "id_ecdsa", "id_rsa"}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(home, ".ssh", name))
	}
	return paths
}

func expandHome(path string) string {
	if path == "~" {
		home, err := os.UserHomeDir()
		if err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
