package server

import (
	"sync"

	"github.com/krish2005tech/burrow/internal/protocol"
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
// client process, or by a guest while t is the owner's, t takes over and the
// caller must close the returned tunnel.
//
// The first case is routine: after a network change the client is back within a
// second, while the server may need a full heartbeat timeout to notice that the
// old connection is dead.
func (r *registry) claim(t *tunnel) (replaced *tunnel, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.tunnels[t.name]
	if old != nil {
		if old.tokenID == t.tokenID && old.instance != "" && old.instance == t.instance {
			r.tunnels[t.name] = t
			return old, nil
		}
		if t.guest && !old.guest {
			return nil, protocol.Errorf(protocol.CodeOwnerActive, "the owner is using %s right now", t.name)
		}
		if t.guest || !old.guest {
			return nil, protocol.Errorf(protocol.CodeSubdomainInUse, "%s is already in use", t.name)
		}
	}
	if r.perToken[t.tokenID] >= r.maxPerToken {
		return nil, protocol.Errorf(protocol.CodeTooManyTunnels, "this token already has %d open tunnels, the maximum", r.maxPerToken)
	}
	if old != nil {
		r.release(old)
	}
	r.tunnels[t.name] = t
	r.perToken[t.tokenID]++
	return old, nil
}

// remove deletes t, unless its name has since passed to another connection.
func (r *registry) remove(t *tunnel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tunnels[t.name] != t {
		return
	}
	r.release(t)
}

// release frees t's name and its place in the token's quota. The caller holds
// the lock.
func (r *registry) release(t *tunnel) {
	delete(r.tunnels, t.name)
	if r.perToken[t.tokenID]--; r.perToken[t.tokenID] == 0 {
		delete(r.perToken, t.tokenID)
	}
}

// disconnect closes all tunnels opened with a token and frees their names.
func (r *registry) disconnect(tokenID string) {
	var closing []*tunnel
	r.mu.Lock()
	for _, t := range r.tunnels {
		if t.tokenID == tokenID {
			r.release(t)
			closing = append(closing, t)
		}
	}
	r.mu.Unlock()
	for _, t := range closing {
		_ = t.session.Close()
	}
}

// live reports who has open tunnels.
func (r *registry) live() (owner, guest bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tunnels {
		if t.guest {
			guest = true
		} else {
			owner = true
		}
	}
	return owner, guest
}
