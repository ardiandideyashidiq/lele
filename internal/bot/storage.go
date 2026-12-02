package bot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// Storage persists the group allowlist in JSON format.
type Storage struct {
	mu      sync.RWMutex
	path    string
	envIDs  map[int64]struct{}
	allowed map[int64]struct{}
}

// NewStorage loads allowed_chats.json if present.
func NewStorage(path string, envIDs map[int64]struct{}) *Storage {
	s := &Storage{
		path:    path,
		envIDs:  envIDs,
		allowed: make(map[int64]struct{}),
	}
	if data, err := os.ReadFile(path); err == nil {
		var ids []int64
		if json.Unmarshal(data, &ids) == nil {
			for _, id := range ids {
				s.allowed[id] = struct{}{}
			}
		}
	}
	return s
}

func (s *Storage) IsAllowed(chatID int64) bool {
	if _, ok := s.envIDs[chatID]; ok {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.allowed[chatID]
	return ok
}

func (s *Storage) Allow(chatID int64) error {
	s.mu.Lock()
	s.allowed[chatID] = struct{}{}
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *Storage) Deny(chatID int64) error {
	s.mu.Lock()
	delete(s.allowed, chatID)
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *Storage) List() []int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := make(map[int64]struct{}, len(s.allowed)+len(s.envIDs))
	for id := range s.envIDs {
		seen[id] = struct{}{}
	}
	for id := range s.allowed {
		seen[id] = struct{}{}
	}
	out := make([]int64, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *Storage) saveLocked() error {
	ids := make([]int64, 0, len(s.allowed))
	for id := range s.allowed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ids, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}
