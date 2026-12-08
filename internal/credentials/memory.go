package credentials

import "sync"

type MemoryStore struct {
	mu      sync.RWMutex
	secrets map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{secrets: make(map[string]string)}
}

func memoryKey(service, account string) string { return service + "\x00" + account }

func (s *MemoryStore) Get(service, account string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, ok := s.secrets[memoryKey(service, account)]
	if !ok {
		return "", Missing(service, account)
	}
	return value, nil
}

func (s *MemoryStore) Set(service, account, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secrets[memoryKey(service, account)] = secret
	return nil
}

func (s *MemoryStore) Delete(service, account string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.secrets, memoryKey(service, account))
	return nil
}
