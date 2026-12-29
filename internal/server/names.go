package server

import (
	"crypto/rand"
	"strings"

	"github.com/krish2005tech/burrow/internal/protocol"
)

var reservedNames = map[string]bool{tunnelHost: true, "www": true, "api": true, "admin": true}

// validateName accepts lowercase DNS labels (RFC 1123).
func validateName(name string) error {
	if len(name) == 0 || len(name) > 63 {
		return protocol.Errorf(protocol.CodeInvalidSubdomain, "subdomain must be 1 to 63 characters long")
	}
	for _, c := range []byte(name) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return protocol.Errorf(protocol.CodeInvalidSubdomain, "subdomain %q may only contain letters, digits and hyphens", name)
		}
	}
	if name[0] == '-' || name[len(name)-1] == '-' {
		return protocol.Errorf(protocol.CodeInvalidSubdomain, "subdomain %q must not start or end with a hyphen", name)
	}
	// Such labels are reserved for encodings like punycode ("xn--"), which
	// browsers may display as lookalikes of other names.
	if len(name) >= 4 && name[2:4] == "--" {
		return protocol.Errorf(protocol.CodeInvalidSubdomain, "subdomain %q must not have hyphens in positions 3 and 4", name)
	}
	if reservedNames[name] {
		return protocol.Errorf(protocol.CodeReservedSubdomain, "subdomain %q is reserved", name)
	}
	return nil
}

// randomName returns 50 random bits, so collisions are not worth retrying and
// names cannot be found by guessing.
func randomName() string {
	return strings.ToLower(rand.Text()[:10])
}
