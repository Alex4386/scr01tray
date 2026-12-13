package mhs

import "sync"

// Sessions keeps one Client per base URL, so the sign-in survives between polls.
type Sessions struct {
	mu      sync.Mutex
	clients map[string]*Client
}

func (s *Sessions) Get(baseURL string) (*Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client, ok := s.clients[baseURL]; ok {
		return client, nil
	}
	client, err := New(baseURL)
	if err != nil {
		return nil, err
	}
	if s.clients == nil {
		s.clients = map[string]*Client{}
	}
	s.clients[baseURL] = client
	return client, nil
}

// Forget drops the session for a base URL, and returns it so it can sign out first.
func (s *Sessions) Forget(baseURL string) *Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	client := s.clients[baseURL]
	delete(s.clients, baseURL)
	return client
}
