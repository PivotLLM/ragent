package ragentd

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/PivotLLM/ragent/pkg/agent"
)

type Server struct {
	config       Config
	registry     *Registry
	sessionLocks map[string]*sync.Mutex
	locksMu      sync.Mutex
}

type Option func(*Server) error

type Request struct {
	ID          string   `json:"id,omitempty"`
	Type        string   `json:"type,omitempty"`
	Session     string   `json:"session,omitempty"`
	Target      string   `json:"target,omitempty"`
	Application string   `json:"application,omitempty"`
	Program     string   `json:"program,omitempty"`
	ProgramArgs []string `json:"program_args,omitempty"`
	Text        string   `json:"text,omitempty"`
}

type Response struct {
	ID       string          `json:"id,omitempty"`
	Type     string          `json:"type"`
	Session  string          `json:"session,omitempty"`
	Target   string          `json:"target,omitempty"`
	Sessions []SessionRecord `json:"sessions,omitempty"`
	Text     string          `json:"text,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func New(config Config, options ...Option) (*Server, error) {
	if config.ListenAddress == "" {
		config.ListenAddress = DefaultListenAddress
	}
	if config.SessionName == "" {
		config.SessionName = agent.DefaultSessionName
	}
	if config.RemoteLogDir == "" {
		config.RemoteLogDir = agent.DefaultRemoteLogDir
	}
	if config.StateDir == "" {
		config.StateDir = DefaultStateDir()
	}
	registry, err := NewRegistry(config.StateDir)
	if err != nil {
		return nil, err
	}

	s := &Server{
		config:       config,
		registry:     registry,
		sessionLocks: make(map[string]*sync.Mutex),
	}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) ListenAndServe(ctx context.Context) error {
	endpoint, err := parseEndpoint(s.config.ListenAddress)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", endpoint.Host)
	if err != nil {
		return fmt.Errorf("listen %s: %w", endpoint.Host, err)
	}
	defer listener.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/request", s.handleHTTP)
	server := &http.Server{
		Handler: mux,
	}

	errC := make(chan error, 1)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		_ = listener.Close()
	}()
	go func() {
		switch endpoint.Scheme {
		case "https":
			cert, err := s.tlsCertificate(endpoint.Hostname())
			if err != nil {
				errC <- err
				return
			}
			tlsListener := tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}})
			errC <- server.Serve(tlsListener)
		case "http":
			errC <- server.Serve(listener)
		default:
			errC <- fmt.Errorf("unsupported listen scheme %q", endpoint.Scheme)
		}
	}()

	err = <-errC
	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (s *Server) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(Response{Type: "error", Error: err.Error()})
		return
	}

	resp := s.Handle(r.Context(), req)
	w.Header().Set("Content-Type", "application/json")
	if resp.Type == "error" {
		w.WriteHeader(http.StatusBadRequest)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func parseEndpoint(value string) (*url.URL, error) {
	if value == "" {
		value = DefaultListenAddress
	}
	if parsed, err := url.Parse(value); err == nil && parsed.Scheme != "" {
		if parsed.Host == "" {
			return nil, fmt.Errorf("listen address %q is missing host", value)
		}
		return parsed, nil
	}
	parsed, err := url.Parse("https://" + value)
	if err != nil {
		return nil, fmt.Errorf("parse listen address %q: %w", value, err)
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("listen address %q is missing host", value)
	}
	return parsed, nil
}

func (s *Server) tlsCertificate(host string) (tls.Certificate, error) {
	certPath := s.config.TLSCertPath
	keyPath := s.config.TLSKeyPath
	if certPath == "" || keyPath == "" {
		certPath = filepath.Join(s.config.StateDir, "tls.crt")
		keyPath = filepath.Join(s.config.StateDir, "tls.key")
	}
	if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil {
		return cert, nil
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0700); err != nil {
		return tls.Certificate{}, fmt.Errorf("create cert dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0700); err != nil {
		return tls.Certificate{}, fmt.Errorf("create key dir: %w", err)
	}
	if err := generateSelfSignedCertificate(certPath, keyPath, host); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certPath, keyPath)
}

func generateSelfSignedCertificate(certPath string, keyPath string, host string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate tls key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return fmt.Errorf("generate tls serial: %w", err)
	}
	template := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else if host != "" {
		template.DNSNames = []string{host}
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("create self-signed cert: %w", err)
	}
	certFile, err := os.OpenFile(certPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("write cert %s: %w", certPath, err)
	}
	defer certFile.Close()
	if err := pem.Encode(certFile, &pem.Block{Type: "CERTIFICATE", Bytes: certDER}); err != nil {
		return fmt.Errorf("encode cert: %w", err)
	}
	keyFile, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("write key %s: %w", keyPath, err)
	}
	defer keyFile.Close()
	if err := pem.Encode(keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}); err != nil {
		return fmt.Errorf("encode key: %w", err)
	}
	return nil
}

func (s *Server) Handle(ctx context.Context, req Request) Response {
	if req.Type == "" {
		req.Type = "send"
	}

	switch req.Type {
	case "send":
		if req.Text == "" {
			return Response{ID: req.ID, Type: "error", Session: req.Session, Error: "missing text"}
		}
		record, err := s.resolveSession(req)
		if err != nil {
			return Response{ID: req.ID, Type: "error", Session: req.Session, Error: err.Error()}
		}
		lock := s.sessionLock(record.ID)
		lock.Lock()
		defer lock.Unlock()

		runner, err := s.agentForSession(record.TmuxSession)
		if err != nil {
			return Response{ID: req.ID, Type: "error", Session: record.ID, Target: record.Target, Error: err.Error()}
		}
		output, err := runner.Request(ctx, record.Target, record.Program, record.ProgramArgs, []byte(req.Text))
		if err != nil {
			return Response{ID: req.ID, Type: "error", Session: record.ID, Target: record.Target, Text: string(output), Error: err.Error()}
		}
		return Response{ID: req.ID, Type: "response", Session: record.ID, Target: record.Target, Text: string(output)}
	case "list":
		sessions, err := s.registry.List()
		if err != nil {
			return Response{ID: req.ID, Type: "error", Error: err.Error()}
		}
		return Response{ID: req.ID, Type: "sessions", Sessions: sessions}
	case "close":
		if req.Session == "" {
			return Response{ID: req.ID, Type: "error", Error: "missing session"}
		}
		record, err := s.registry.Get(req.Session)
		if err != nil {
			return Response{ID: req.ID, Type: "error", Session: req.Session, Error: err.Error()}
		}
		lock := s.sessionLock(record.ID)
		lock.Lock()
		defer lock.Unlock()

		runner, err := s.agentForSession(record.TmuxSession)
		if err != nil {
			return Response{ID: req.ID, Type: "error", Session: record.ID, Target: record.Target, Error: err.Error()}
		}
		if err := runner.Close(ctx, record.Target, record.TmuxSession); err != nil {
			return Response{ID: req.ID, Type: "error", Session: record.ID, Target: record.Target, Error: err.Error()}
		}
		if err := s.registry.Remove(record.ID); err != nil {
			return Response{ID: req.ID, Type: "error", Session: record.ID, Target: record.Target, Error: err.Error()}
		}
		return Response{ID: req.ID, Type: "closed", Session: record.ID, Target: record.Target}
	default:
		return Response{ID: req.ID, Type: "error", Session: req.Session, Error: "unknown request type " + req.Type}
	}
}

func (s *Server) resolveSession(req Request) (SessionRecord, error) {
	if req.Session != "" {
		return s.registry.Get(req.Session)
	}

	target := req.Target
	if target == "" {
		target = s.config.Target
	}
	var program string
	var programArgs []string
	if req.Application != "" {
		application, ok := s.config.Applications[req.Application]
		if !ok {
			return SessionRecord{}, fmt.Errorf("unknown application %q", req.Application)
		}
		program = application.Command
		programArgs = append([]string(nil), application.Args...)
	} else {
		if req.Program != "" || req.ProgramArgs != nil {
			return SessionRecord{}, errors.New("client-supplied program is not allowed; use application")
		}
		program = s.config.Program
		if program == "" {
			return SessionRecord{}, errors.New("missing application")
		}
		programArgs = s.config.ProgramArgs
	}
	return s.registry.Create(target, program, programArgs)
}

func (s *Server) agentForSession(session string) (*agent.Agent, error) {
	options := []agent.Option{
		agent.WithIdentityFiles(s.config.IdentityFiles...),
		agent.WithInsecureHostKey(s.config.InsecureHostKey),
		agent.WithConnectTimeout(s.config.ConnectTimeout),
		agent.WithTTY(s.config.TTY),
		agent.WithSessionName(session),
		agent.WithRemoteLogDir(s.config.RemoteLogDir),
		agent.WithInitialRequestDelay(s.config.InitialRequestDelay),
		agent.WithResponseIdleTimeout(s.config.ResponseIdleTimeout),
		agent.WithCommandTimeout(s.config.CommandTimeout),
		agent.WithCleanTTYOutput(!s.config.RawTTYOutput),
	}
	if s.config.NoAutoConfirm {
		options = append(options, agent.WithPromptResponses())
	} else if s.config.PromptResponses != nil {
		responses := make([]agent.PromptResponse, 0, len(s.config.PromptResponses))
		for _, response := range s.config.PromptResponses {
			responses = append(responses, agent.PromptResponse{
				Name:             response.Name,
				Contains:         append([]string(nil), response.Contains...),
				Response:         response.Response,
				SendRequestAfter: response.SendRequestAfter,
			})
		}
		options = append(options, agent.WithPromptResponses(responses...))
	}
	if s.config.ReadySignals != nil {
		signals := make([]agent.ReadySignal, 0, len(s.config.ReadySignals))
		for _, signal := range s.config.ReadySignals {
			signals = append(signals, agent.ReadySignal{
				Name:     signal.Name,
				Contains: append([]string(nil), signal.Contains...),
			})
		}
		options = append(options, agent.WithReadySignals(signals...))
	}
	if s.config.KnownHostsPath != "" {
		options = append(options, agent.WithKnownHostsPath(s.config.KnownHostsPath))
	}
	return agent.New(options...)
}

func (s *Server) sessionLock(session string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	lock := s.sessionLocks[session]
	if lock == nil {
		lock = &sync.Mutex{}
		s.sessionLocks[session] = lock
	}
	return lock
}
