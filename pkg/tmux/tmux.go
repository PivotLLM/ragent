package tmux

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PivotLLM/ragent/pkg/shellquote"
	"github.com/PivotLLM/ragent/pkg/sshclient"
)

const (
	DefaultSessionName = "default"
	DefaultLogDir      = "/tmp/ragent/sessions"
)

var safeSession = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

type Runner interface {
	Run(context.Context, string) (sshclient.Result, error)
}

type Controller struct {
	runner  Runner
	session string
	logDir  string
}

type Option func(*Controller) error

func New(runner Runner, options ...Option) (*Controller, error) {
	if runner == nil {
		return nil, errors.New("tmux runner is required")
	}
	c := &Controller{
		runner:  runner,
		session: DefaultSessionName,
		logDir:  DefaultLogDir,
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(c); err != nil {
			return nil, err
		}
	}
	c.session = SanitizeSessionName(c.session)
	if c.session == "" {
		return nil, errors.New("tmux session name cannot be empty")
	}
	if strings.TrimSpace(c.logDir) == "" {
		return nil, errors.New("tmux log dir cannot be empty")
	}
	return c, nil
}

func WithSessionName(name string) Option {
	return func(c *Controller) error {
		c.session = name
		return nil
	}
}

func WithLogDir(dir string) Option {
	return func(c *Controller) error {
		c.logDir = dir
		return nil
	}
}

func SanitizeSessionName(name string) string {
	name = strings.TrimSpace(name)
	name = safeSession.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	return name
}

func (c *Controller) SessionName() string {
	return c.session
}

func (c *Controller) LogPath() string {
	return path.Join(c.logDir, c.session+".log")
}

func (c *Controller) RegistryDir() string {
	return path.Join(c.logDir, "registry")
}

func (c *Controller) RegistryPath() string {
	return path.Join(c.RegistryDir(), c.session+".session")
}

func (c *Controller) Ensure(ctx context.Context, command string) error {
	if c.Exists(ctx) {
		if err := c.ensureLog(ctx, false); err != nil {
			return err
		}
		if err := c.register(ctx, command); err != nil {
			return err
		}
		return c.EnablePipe(ctx)
	}

	remote := "tmux new-session -d -s " + shellquote.Quote(c.session) + " " + shellquote.Quote(command)
	if _, err := c.runner.Run(ctx, remote); err != nil {
		return fmt.Errorf("create tmux session %s: %w", c.session, err)
	}
	if err := c.ensureLog(ctx, true); err != nil {
		return err
	}
	if err := c.register(ctx, command); err != nil {
		return err
	}
	return c.EnablePipe(ctx)
}

func (c *Controller) ensureLog(ctx context.Context, truncate bool) error {
	op := "touch"
	if truncate {
		op = ": >"
	}
	remote := "mkdir -p " + shellquote.Quote(c.logDir) + " && " + op + " " + shellquote.Quote(c.LogPath())
	if _, err := c.runner.Run(ctx, remote); err != nil {
		return fmt.Errorf("prepare tmux log %s: %w", c.LogPath(), err)
	}
	return nil
}

func (c *Controller) Exists(ctx context.Context) bool {
	_, err := c.runner.Run(ctx, "tmux has-session -t "+shellquote.Quote(c.session))
	return err == nil
}

func (c *Controller) Close(ctx context.Context) error {
	remote := strings.Join([]string{
		"tmux kill-session -t " + shellquote.Quote(c.session) + " 2>/dev/null || true",
		"rm -f " + shellquote.Quote(c.RegistryPath()),
	}, " && ")
	if _, err := c.runner.Run(ctx, remote); err != nil {
		return fmt.Errorf("close tmux session %s: %w", c.session, err)
	}
	return nil
}

func ListRegistered(ctx context.Context, runner Runner, logDir string) ([]string, error) {
	if runner == nil {
		return nil, errors.New("tmux runner is required")
	}
	if strings.TrimSpace(logDir) == "" {
		return nil, errors.New("tmux log dir cannot be empty")
	}

	registryDir := path.Join(logDir, "registry")
	remote := strings.Join([]string{
		"for f in " + shellquote.Quote(registryDir) + "/*.session; do",
		"[ -e \"$f\" ] || continue;",
		"s=${f##*/}; s=${s%.session};",
		"if tmux has-session -t \"$s\" 2>/dev/null; then printf '%s\\n' \"$s\"; else rm -f \"$f\"; fi;",
		"done",
	}, " ")
	result, err := runner.Run(ctx, remote)
	if err != nil {
		return nil, fmt.Errorf("list tmux sessions: %w", err)
	}

	var sessions []string
	for _, line := range strings.Split(string(result.Stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sessions = append(sessions, line)
	}
	return sessions, nil
}

func (c *Controller) register(ctx context.Context, command string) error {
	metadata := "session=" + c.session + "\ncommand=" + command + "\n"
	remote := strings.Join([]string{
		"mkdir -p " + shellquote.Quote(c.RegistryDir()),
		"printf %s " + shellquote.Quote(metadata) + " > " + shellquote.Quote(c.RegistryPath()),
	}, " && ")
	if _, err := c.runner.Run(ctx, remote); err != nil {
		return fmt.Errorf("register tmux session %s: %w", c.session, err)
	}
	return nil
}

func (c *Controller) EnablePipe(ctx context.Context) error {
	cmd := strings.Join([]string{
		"tmux pipe-pane -t " + shellquote.Quote(c.session),
		"tmux pipe-pane -t " + shellquote.Quote(c.session) + " " + shellquote.Quote("cat >> "+c.LogPath()),
	}, " && ")
	if _, err := c.runner.Run(ctx, cmd); err != nil {
		return fmt.Errorf("enable tmux pipe for %s: %w", c.session, err)
	}
	return nil
}

func (c *Controller) SendLine(ctx context.Context, text string) error {
	if text != "" {
		if _, err := c.runner.Run(ctx, "tmux send-keys -t "+shellquote.Quote(c.session)+" -l -- "+shellquote.Quote(text)); err != nil {
			return fmt.Errorf("send tmux text: %w", err)
		}
	}
	return c.SendEnter(ctx)
}

func (c *Controller) SendEnter(ctx context.Context) error {
	if _, err := c.runner.Run(ctx, "tmux send-keys -t "+shellquote.Quote(c.session)+" Enter"); err != nil {
		return fmt.Errorf("send tmux enter: %w", err)
	}
	return nil
}

func (c *Controller) Capture(ctx context.Context) ([]byte, error) {
	result, err := c.runner.Run(ctx, "tmux capture-pane -p -t "+shellquote.Quote(c.session)+" -S -2000")
	if err != nil {
		return nil, fmt.Errorf("capture tmux pane: %w", err)
	}
	return result.Stdout, nil
}

func (c *Controller) LogSize(ctx context.Context) (int64, error) {
	result, err := c.runner.Run(ctx, "wc -c < "+shellquote.Quote(c.LogPath()))
	if err != nil {
		return 0, fmt.Errorf("read tmux log size: %w", err)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(result.Stdout)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse tmux log size %q: %w", strings.TrimSpace(string(result.Stdout)), err)
	}
	return size, nil
}

func (c *Controller) ReadLogFrom(ctx context.Context, offset int64) ([]byte, error) {
	start := offset + 1
	if start < 1 {
		start = 1
	}
	result, err := c.runner.Run(ctx, "tail -c +"+strconv.FormatInt(start, 10)+" "+shellquote.Quote(c.LogPath()))
	if err != nil {
		return nil, fmt.Errorf("read tmux log: %w", err)
	}
	return result.Stdout, nil
}

func (c *Controller) WaitForPane(ctx context.Context, interval time.Duration, fn func([]byte) (bool, error)) error {
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		pane, err := c.Capture(ctx)
		if err != nil {
			return err
		}
		ok, err := fn(pane)
		if ok || err != nil {
			return err
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
