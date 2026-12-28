package server

import (
	"sync"

	"burrow/internal/protocol"
)

// registry maps subdomains to live tunnels. Lookups happen on every public
// request and changes only on connect and disconnect, hence the RWMutex.
type registry struct {
	mu      sync.RWMutex
	tunnels map[string]*tunnel
}

func newRegistry() *registry {
	return &registry{tunnels: make(map[string]*tunnel)}
}

func (r *registry) lookup(name string) (*tunnel, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tunnels[name]
	return t, ok
}

func (r *registry) add(t *tunnel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, taken := r.tunnels[t.name]; taken {
		return protocol.Errorf(protocol.CodeSubdomainInUse, "subdomain %q is already in use", t.name)
	}
	r.tunnels[t.name] = t
	return nil
}

// remove deletes t, unless its name has since passed to another tunnel.
func (r *registry) remove(t *tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tunnels[t.name] == t {
		delete(r.tunnels, t.name)
	}
}
