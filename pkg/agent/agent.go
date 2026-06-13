package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/PivotLLM/ragent/pkg/shellquote"
	"github.com/PivotLLM/ragent/pkg/sshclient"
	"github.com/PivotLLM/ragent/pkg/tmux"
)

const (
	DefaultSSHPath             = "ssh"
	DefaultRequestSuffix       = "\n"
	DefaultResponseIdleTimeout = 5 * time.Second
	DefaultCommandTimeout      = 10 * time.Minute
	DefaultTTY                 = true
	DefaultInitialRequestDelay = 750 * time.Millisecond
	DefaultSessionName         = tmux.DefaultSessionName
	DefaultRemoteLogDir        = tmux.DefaultLogDir
	DefaultConnectTimeout      = sshclient.DefaultConnectTimeout
)

var (
	ErrMissingTarget  = errors.New("missing ssh target")
	ErrMissingProgram = errors.New("missing remote program")
)

type Agent struct {
	sshPath             string
	extraSSHArgs        []string
	identityFiles       []string
	knownHostsPath      string
	insecureHostKey     bool
	connectTimeout      time.Duration
	allocateTTY         bool
	sessionName         string
	remoteLogDir        string
	requestSuffix       string
	requestSuffixSet    bool
	initialRequestDelay time.Duration
	responseIdleTimeout time.Duration
	commandTimeout      time.Duration
	promptResponses     []PromptResponse
	readySignals        []ReadySignal
	cleanTTYOutput      bool
}

type Option func(*Agent) error

type PromptResponse struct {
	Name             string
	Contains         []string
	Response         string
	SendRequestAfter bool
}

type ReadySignal struct {
	Name     string
	Contains []string
}

func New(options ...Option) (*Agent, error) {
	a := &Agent{
		sshPath:             DefaultSSHPath,
		allocateTTY:         DefaultTTY,
		sessionName:         DefaultSessionName,
		remoteLogDir:        DefaultRemoteLogDir,
		connectTimeout:      sshclient.DefaultConnectTimeout,
		requestSuffix:       DefaultRequestSuffix,
		initialRequestDelay: DefaultInitialRequestDelay,
		responseIdleTimeout: DefaultResponseIdleTimeout,
		commandTimeout:      DefaultCommandTimeout,
	}

	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(a); err != nil {
			return nil, err
		}
	}

	if a.responseIdleTimeout < 0 {
		return nil, errors.New("response idle timeout cannot be negative")
	}
	if a.commandTimeout < 0 {
		return nil, errors.New("command timeout cannot be negative")
	}
	if a.initialRequestDelay < 0 {
		return nil, errors.New("initial request delay cannot be negative")
	}
	if a.connectTimeout < 0 {
		return nil, errors.New("connect timeout cannot be negative")
	}
	if strings.TrimSpace(a.sessionName) == "" {
		return nil, errors.New("session name cannot be empty")
	}

	return a, nil
}

func WithSSHPath(path string) Option {
	return func(a *Agent) error {
		a.sshPath = path
		return nil
	}
}

func WithExtraSSHArgs(args ...string) Option {
	return func(a *Agent) error {
		a.extraSSHArgs = append([]string(nil), args...)
		return nil
	}
}

func WithIdentityFiles(paths ...string) Option {
	return func(a *Agent) error {
		a.identityFiles = append([]string(nil), paths...)
		return nil
	}
}

func WithKnownHostsPath(path string) Option {
	return func(a *Agent) error {
		a.knownHostsPath = path
		return nil
	}
}

func WithInsecureHostKey(enabled bool) Option {
	return func(a *Agent) error {
		a.insecureHostKey = enabled
		return nil
	}
}

func WithConnectTimeout(timeout time.Duration) Option {
	return func(a *Agent) error {
		a.connectTimeout = timeout
		return nil
	}
}

func WithTTY(enabled bool) Option {
	return func(a *Agent) error {
		a.allocateTTY = enabled
		return nil
	}
}

func WithSessionName(name string) Option {
	return func(a *Agent) error {
		a.sessionName = name
		return nil
	}
}

func WithRemoteLogDir(dir string) Option {
	return func(a *Agent) error {
		a.remoteLogDir = dir
		return nil
	}
}

func WithRequestSuffix(suffix string) Option {
	return func(a *Agent) error {
		a.requestSuffix = suffix
		a.requestSuffixSet = true
		return nil
	}
}

func WithInitialRequestDelay(delay time.Duration) Option {
	return func(a *Agent) error {
		a.initialRequestDelay = delay
		return nil
	}
}

func WithResponseIdleTimeout(timeout time.Duration) Option {
	return func(a *Agent) error {
		a.responseIdleTimeout = timeout
		return nil
	}
}

func WithCommandTimeout(timeout time.Duration) Option {
	return func(a *Agent) error {
		a.commandTimeout = timeout
		return nil
	}
}

func WithPromptResponses(responses ...PromptResponse) Option {
	return func(a *Agent) error {
		a.promptResponses = append([]PromptResponse(nil), responses...)
		return nil
	}
}

func WithReadySignals(signals ...ReadySignal) Option {
	return func(a *Agent) error {
		a.readySignals = append([]ReadySignal(nil), signals...)
		return nil
	}
}

func WithCleanTTYOutput(enabled bool) Option {
	return func(a *Agent) error {
		a.cleanTTYOutput = enabled
		return nil
	}
}

func (a *Agent) Request(ctx context.Context, target string, program string, programArgs []string, input []byte) ([]byte, error) {
	if strings.TrimSpace(target) == "" {
		return nil, ErrMissingTarget
	}
	if strings.TrimSpace(program) == "" {
		return nil, ErrMissingProgram
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if a.commandTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.commandTimeout)
		defer cancel()
	}

	sshOptions := []sshclient.Option{
		sshclient.WithIdentityFiles(a.identityFiles...),
		sshclient.WithInsecureHostKey(a.insecureHostKey),
		sshclient.WithConnectTimeout(a.connectTimeout),
	}
	if a.knownHostsPath != "" {
		sshOptions = append(sshOptions, sshclient.WithKnownHostsPath(a.knownHostsPath))
	}

	client, err := sshclient.New(target, sshOptions...)
	if err != nil {
		return nil, err
	}

	controller, err := tmux.New(
		client,
		tmux.WithSessionName(a.sessionName),
		tmux.WithLogDir(a.remoteLogDir),
	)
	if err != nil {
		return nil, err
	}

	if err := controller.Ensure(ctx, remoteCommand(program, programArgs)); err != nil {
		return nil, err
	}
	if err := a.waitReady(ctx, controller); err != nil {
		return nil, err
	}

	offset, err := controller.LogSize(ctx)
	if err != nil {
		return nil, err
	}
	if err := controller.SendLine(ctx, strings.TrimRight(string(input), "\r\n")); err != nil {
		return nil, err
	}

	output, err := a.waitResponse(ctx, controller, offset)
	if err != nil {
		return output, err
	}
	return output, nil
}

func (a *Agent) Close(ctx context.Context, target string, session string) error {
	controller, err := a.controller(ctx, target, session)
	if err != nil {
		return err
	}
	return controller.Close(ctx)
}

func (a *Agent) List(ctx context.Context, target string) ([]string, error) {
	if strings.TrimSpace(target) == "" {
		return nil, ErrMissingTarget
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := a.sshClient(target)
	if err != nil {
		return nil, err
	}
	return tmux.ListRegistered(ctx, client, a.remoteLogDir)
}

func (a *Agent) controller(ctx context.Context, target string, session string) (*tmux.Controller, error) {
	if strings.TrimSpace(target) == "" {
		return nil, ErrMissingTarget
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := a.sshClient(target)
	if err != nil {
		return nil, err
	}
	if session == "" {
		session = a.sessionName
	}
	return tmux.New(
		client,
		tmux.WithSessionName(session),
		tmux.WithLogDir(a.remoteLogDir),
	)
}

func (a *Agent) sshClient(target string) (*sshclient.Client, error) {
	sshOptions := []sshclient.Option{
		sshclient.WithIdentityFiles(a.identityFiles...),
		sshclient.WithInsecureHostKey(a.insecureHostKey),
		sshclient.WithConnectTimeout(a.connectTimeout),
	}
	if a.knownHostsPath != "" {
		sshOptions = append(sshOptions, sshclient.WithKnownHostsPath(a.knownHostsPath))
	}
	return sshclient.New(target, sshOptions...)
}

func (a *Agent) output(raw []byte) []byte {
	if !a.allocateTTY || !a.cleanTTYOutput {
		return raw
	}
	return cleanTerminalOutput(raw)
}

func (a *Agent) waitReady(ctx context.Context, controller *tmux.Controller) error {
	fired := make(map[string]bool)
	timer := time.NewTimer(a.initialRequestDelay)
	defer timer.Stop()

	for {
		pane, err := controller.Capture(ctx)
		if err != nil {
			return err
		}
		text := terminalText(pane)
		if containsAnyReadySignal(text, a.readySignals) {
			return nil
		}

		for _, rule := range a.promptResponses {
			key := rule.Name
			if key == "" {
				key = strings.Join(rule.Contains, "\x00")
			}
			if fired[key] || !containsAll(text, rule.Contains) {
				continue
			}
			fired[key] = true
			if err := sendPromptResponse(ctx, controller, rule.Response); err != nil {
				return err
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(a.initialRequestDelay)
		}

		select {
		case <-timer.C:
			return nil
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (a *Agent) waitResponse(ctx context.Context, controller *tmux.Controller, offset int64) ([]byte, error) {
	var last []byte
	var idleTimer *time.Timer
	var idleC <-chan time.Time
	if a.responseIdleTimeout > 0 {
		idleTimer = time.NewTimer(a.responseIdleTimeout)
		if !idleTimer.Stop() {
			<-idleTimer.C
		}
		idleC = idleTimer.C
		defer idleTimer.Stop()
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		data, err := controller.ReadLogFrom(ctx, offset)
		if err != nil {
			return a.output(last), err
		}
		if len(data) > len(last) {
			last = append([]byte(nil), data...)
			if answer, ok := extractMarkedAnswer(data); ok {
				return []byte(answer + "\n"), nil
			}
			if idleTimer != nil {
				if !idleTimer.Stop() {
					select {
					case <-idleTimer.C:
					default:
					}
				}
				idleTimer.Reset(a.responseIdleTimeout)
			}
		}

		select {
		case <-ticker.C:
		case <-idleC:
			return a.output(last), nil
		case <-ctx.Done():
			return a.output(last), ctx.Err()
		}
	}
}

func containsAnyReadySignal(text string, signals []ReadySignal) bool {
	for _, signal := range signals {
		if containsAll(text, signal.Contains) {
			return true
		}
	}
	return false
}

func sendPromptResponse(ctx context.Context, controller *tmux.Controller, response string) error {
	response = strings.TrimRight(response, "\r\n")
	if response == "" {
		return controller.SendEnter(ctx)
	}
	return controller.SendLine(ctx, response)
}

func (a *Agent) effectiveRequestSuffix() string {
	if a.allocateTTY && !a.requestSuffixSet {
		return "\r"
	}
	return a.requestSuffix
}

func remoteCommand(program string, programArgs []string) string {
	quoted := make([]string, 0, len(programArgs)+1)
	quoted = append(quoted, shellquote.Quote(program))
	for _, arg := range programArgs {
		quoted = append(quoted, shellquote.Quote(arg))
	}

	return "exec " + strings.Join(quoted, " ")
}

func appendRequestSuffix(input []byte, suffix string) []byte {
	output := append([]byte(nil), input...)
	if suffix == "" || bytes.HasSuffix(output, []byte(suffix)) {
		return output
	}
	if suffix == "\r" && bytes.HasSuffix(output, []byte("\n")) {
		if len(output) >= 2 && output[len(output)-2] == '\r' {
			return output[:len(output)-1]
		}
		output[len(output)-1] = '\r'
		return output
	}
	return append(output, suffix...)
}

func copyStream(wg *sync.WaitGroup, reader io.Reader, buffer *bytes.Buffer, mu *sync.Mutex, activity chan<- struct{}, onData ...func([]byte)) {
	defer wg.Done()

	chunk := make([]byte, 4096)
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			mu.Lock()
			buffer.Write(chunk[:n])
			mu.Unlock()
			if activity != nil {
				select {
				case activity <- struct{}{}:
				default:
				}
			}
			for _, fn := range onData {
				if fn != nil {
					fn(chunk[:n])
				}
			}
		}
		if err != nil {
			return
		}
	}
}

type interaction struct {
	stdin         io.Writer
	stdinMu       *sync.Mutex
	stateMu       sync.Mutex
	request       []byte
	suffix        string
	rules         []PromptResponse
	readySignals  []ReadySignal
	rawTranscript []byte
	fired         map[string]bool
	requestSent   bool
	ready         bool
	readyC        chan struct{}
	resetDelay    chan struct{}
}

func newInteraction(stdin io.Writer, stdinMu *sync.Mutex, request []byte, suffix string, rules []PromptResponse, readySignals []ReadySignal) *interaction {
	return &interaction{
		stdin:        stdin,
		stdinMu:      stdinMu,
		request:      append([]byte(nil), request...),
		suffix:       suffix,
		rules:        append([]PromptResponse(nil), rules...),
		readySignals: append([]ReadySignal(nil), readySignals...),
		fired:        make(map[string]bool),
		readyC:       make(chan struct{}),
		resetDelay:   make(chan struct{}, 1),
	}
}

func (i *interaction) WaitUntilReady(ctx context.Context, delay time.Duration) error {
	i.stateMu.Lock()
	ready := i.ready
	readyC := i.readyC
	i.stateMu.Unlock()
	if ready {
		return nil
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	for {
		select {
		case <-readyC:
			return nil
		case <-timer.C:
			return nil
		case <-i.resetDelay:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(delay)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (i *interaction) SendRequest() error {
	i.stateMu.Lock()
	if i.requestSent {
		i.stateMu.Unlock()
		return nil
	}
	i.requestSent = true
	i.stateMu.Unlock()

	return i.write(appendRequestSuffix(i.request, i.suffix))
}

func (i *interaction) Observe(data []byte) error {
	i.stateMu.Lock()
	i.rawTranscript = append(i.rawTranscript, data...)
	if len(i.rawTranscript) > 65536 {
		i.rawTranscript = append([]byte(nil), i.rawTranscript[len(i.rawTranscript)-65536:]...)
	}
	transcript := terminalText(i.rawTranscript)

	var payload []byte
	for _, rule := range i.rules {
		key := rule.Name
		if key == "" {
			key = strings.Join(rule.Contains, "\x00")
		}
		if i.fired[key] || !containsAll(transcript, rule.Contains) {
			continue
		}

		i.fired[key] = true
		payload = append(payload, []byte(rule.Response)...)
		if rule.SendRequestAfter {
			i.requestSent = true
			payload = append(payload, appendRequestSuffix(i.request, i.suffix)...)
		}
	}
	i.detectReadyLocked(transcript)
	i.stateMu.Unlock()

	if len(payload) == 0 {
		return nil
	}
	i.resetRequestDelay()
	return i.write(payload)
}

func (i *interaction) detectReadyLocked(transcript string) {
	if i.ready {
		return
	}
	for _, signal := range i.readySignals {
		if containsAll(transcript, signal.Contains) {
			i.ready = true
			close(i.readyC)
			return
		}
	}
}

func (i *interaction) resetRequestDelay() {
	select {
	case i.resetDelay <- struct{}{}:
	default:
	}
}

func (i *interaction) write(payload []byte) error {
	i.stdinMu.Lock()
	defer i.stdinMu.Unlock()

	_, err := io.Copy(i.stdin, bytes.NewReader(payload))
	return err
}

func containsAll(text string, needles []string) bool {
	for _, needle := range needles {
		if needle == "" {
			continue
		}
		if !strings.Contains(text, needle) {
			return false
		}
	}
	return true
}

func terminalText(data []byte) string {
	var out strings.Builder
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch {
		case b == 0x1b:
			out.WriteByte(' ')
			i = skipEscape(data, i)
		case b == '\r' || b == '\n' || b == '\t':
			out.WriteByte(' ')
		case b < 0x20 || b == 0x7f:
			out.WriteByte(' ')
		default:
			out.WriteByte(b)
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func cleanTerminalOutput(data []byte) []byte {
	if answer, ok := extractMarkedAnswer(data); ok {
		return []byte(answer + "\n")
	}

	lines := terminalLines(data)
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cleaned = append(cleaned, line)
	}
	if len(cleaned) == 0 {
		return nil
	}
	return []byte(strings.Join(cleaned, "\n") + "\n")
}

func extractMarkedAnswer(data []byte) (string, bool) {
	lines := terminalLines(data)
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		marker := strings.LastIndex(line, "●")
		if marker < 0 {
			continue
		}

		answer := strings.TrimSpace(line[marker+len("●"):])
		if !isLikelyMarkedAnswer(answer) {
			continue
		}

		return answer, true
	}

	return "", false
}

func isLikelyMarkedAnswer(answer string) bool {
	if answer == "" {
		return false
	}

	lower := strings.ToLower(answer)
	skips := []string{
		"/effort",
		"/doctor",
		"/model",
		"setup issue",
		"bypass permissions",
	}
	for _, skip := range skips {
		if strings.Contains(lower, skip) {
			return false
		}
	}

	return true
}

func terminalLines(data []byte) []string {
	var out strings.Builder
	for i := 0; i < len(data); i++ {
		b := data[i]
		switch {
		case b == 0x1b:
			i = skipEscape(data, i)
		case b == '\r' || b == '\n':
			out.WriteByte('\n')
		case b == '\b':
			text := out.String()
			if len(text) > 0 {
				out.Reset()
				out.WriteString(text[:len(text)-1])
			}
		case b == '\t':
			out.WriteByte(' ')
		case b < 0x20 || b == 0x7f:
			out.WriteByte(' ')
		default:
			out.WriteByte(b)
		}
	}

	return strings.Split(out.String(), "\n")
}

func skipEscape(data []byte, start int) int {
	if start+1 >= len(data) {
		return start
	}

	switch data[start+1] {
	case '[':
		for i := start + 2; i < len(data); i++ {
			if data[i] >= 0x40 && data[i] <= 0x7e {
				return i
			}
		}
	case ']':
		for i := start + 2; i < len(data); i++ {
			if data[i] == 0x07 {
				return i
			}
			if data[i] == 0x1b && i+1 < len(data) && data[i+1] == '\\' {
				return i + 1
			}
		}
	default:
		return start + 1
	}

	return len(data) - 1
}

func stdoutSnapshot(buffer *bytes.Buffer, mu *sync.Mutex) []byte {
	mu.Lock()
	defer mu.Unlock()
	return append([]byte(nil), buffer.Bytes()...)
}

func stderrSnapshot(buffer *bytes.Buffer, mu *sync.Mutex) []byte {
	mu.Lock()
	defer mu.Unlock()
	return append([]byte(nil), buffer.Bytes()...)
}

func commandError(err error, stderr []byte) error {
	message := strings.TrimSpace(string(stderr))
	if message == "" {
		return fmt.Errorf("ssh command failed: %w", err)
	}
	if len(message) > 4096 {
		message = message[:4096] + "..."
	}
	return fmt.Errorf("ssh command failed: %w: %s", err, message)
}
