package ragentd

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/PivotLLM/ragent/pkg/tmux"
)

type SessionRecord struct {
	ID          string    `json:"id"`
	Target      string    `json:"target"`
	Program     string    `json:"program"`
	ProgramArgs []string  `json:"program_args,omitempty"`
	TmuxSession string    `json:"tmux_session"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Registry struct {
	dir string
}

func NewRegistry(stateDir string) (*Registry, error) {
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	dir := filepath.Join(stateDir, "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create session registry %s: %w", dir, err)
	}
	return &Registry{dir: dir}, nil
}

func (r *Registry) Get(id string) (SessionRecord, error) {
	if id == "" {
		return SessionRecord{}, errors.New("missing session id")
	}
	data, err := os.ReadFile(r.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return SessionRecord{}, fmt.Errorf("unknown session %q", id)
	}
	if err != nil {
		return SessionRecord{}, fmt.Errorf("read session %q: %w", id, err)
	}
	var record SessionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return SessionRecord{}, fmt.Errorf("parse session %q: %w", id, err)
	}
	return record, nil
}

func (r *Registry) Create(target string, program string, programArgs []string) (SessionRecord, error) {
	if target == "" {
		return SessionRecord{}, errors.New("missing target")
	}
	if program == "" {
		return SessionRecord{}, errors.New("missing program")
	}

	now := time.Now().UTC()
	for attempts := 0; attempts < 10; attempts++ {
		id, err := randomID()
		if err != nil {
			return SessionRecord{}, err
		}
		record := SessionRecord{
			ID:          id,
			Target:      target,
			Program:     program,
			ProgramArgs: append([]string(nil), programArgs...),
			TmuxSession: tmux.SanitizeSessionName("ragent-" + id),
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := r.Put(record, os.O_EXCL); err == nil {
			return record, nil
		} else if !errors.Is(err, os.ErrExist) {
			return SessionRecord{}, err
		}
	}
	return SessionRecord{}, errors.New("generate unique session id")
}

func (r *Registry) Put(record SessionRecord, flag int) error {
	if record.ID == "" {
		return errors.New("missing session id")
	}
	record.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session %q: %w", record.ID, err)
	}
	data = append(data, '\n')

	file, err := os.OpenFile(r.path(record.ID), os.O_WRONLY|os.O_CREATE|flag, 0600)
	if err != nil {
		return fmt.Errorf("write session %q: %w", record.ID, err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("write session %q: %w", record.ID, err)
	}
	return nil
}

func (r *Registry) Remove(id string) error {
	if id == "" {
		return errors.New("missing session id")
	}
	if err := os.Remove(r.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session %q: %w", id, err)
	}
	return nil
}

func (r *Registry) List() ([]SessionRecord, error) {
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	records := make([]SessionRecord, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := entry.Name()[:len(entry.Name())-len(".json")]
		record, err := r.Get(id)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (r *Registry) path(id string) string {
	return filepath.Join(r.dir, id+".json")
}

func randomID() (string, error) {
	var bytes [8]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	return hex.EncodeToString(bytes[:]), nil
}
