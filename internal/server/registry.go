package server

import (
	"sync"

	"burrow/internal/protocol"
)

// registry maps subdomains to live tunnels. Lookups happen on every public
// request and changes only on connect and disconnect, hence the RWMutex.
type registry struct {
	maxPerToken int

	mu       sync.RWMutex
	tunnels  map[string]*tunnel
	perToken map[string]int
}

func newRegistry(maxPerToken int) *registry {
	return &registry{
		maxPerToken: maxPerToken,
		tunnels:     make(map[string]*tunnel),
		perToken:    make(map[string]int),
	}
}

func (r *registry) lookup(name string) (*tunnel, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tunnels[name]
	return t, ok
}

// claim registers t. If the name is held by an earlier connection of the same
// client process, t takes over and the caller must close the returned tunnel.
//
// That case is routine: after a network change the client is back within a
// second, while the server may need a full heartbeat timeout to notice that the
// old connection is dead.
func (r *registry) claim(t *tunnel) (replaced *tunnel, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old, taken := r.tunnels[t.name]; taken {
		if old.tokenID != t.tokenID || old.instance == "" || old.instance != t.instance {
			return nil, protocol.Errorf(protocol.CodeSubdomainInUse, "subdomain %q is already in use", t.name)
		}
		r.tunnels[t.name] = t
		return old, nil
	}
	if r.perToken[t.tokenID] >= r.maxPerToken {
		return nil, protocol.Errorf(protocol.CodeTooManyTunnels, "this token already has %d open tunnels, the maximum", r.maxPerToken)
	}
	r.tunnels[t.name] = t
	r.perToken[t.tokenID]++
	return nil, nil
}

// remove deletes t, unless its name has since passed to another connection.
func (r *registry) remove(t *tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tunnels[t.name] != t {
		return
	}
	delete(r.tunnels, t.name)
	if r.perToken[t.tokenID]--; r.perToken[t.tokenID] == 0 {
		delete(r.perToken, t.tokenID)
	}
}
