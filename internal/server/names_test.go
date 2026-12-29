package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/krish2005tech/burrow/internal/protocol"
)

func TestValidateName(t *testing.T) {
	for _, name := range []string{"a", "7", "my-app", "a--b", strings.Repeat("a", 63), randomName()} {
		if err := validateName(name); err != nil {
			t.Errorf("%q rejected: %v", name, err)
		}
	}
	for name, code := range map[string]protocol.ErrorCode{
		"":                      protocol.CodeInvalidSubdomain,
		strings.Repeat("a", 64): protocol.CodeInvalidSubdomain,
		"-a":                    protocol.CodeInvalidSubdomain,
		"a-":                    protocol.CodeInvalidSubdomain,
		"a.b":                   protocol.CodeInvalidSubdomain,
		"a_b":                   protocol.CodeInvalidSubdomain,
		"é":                     protocol.CodeInvalidSubdomain,
		"xn--80ak6aa92e":        protocol.CodeInvalidSubdomain,
		"tunnel":                protocol.CodeReservedSubdomain,
		"www":                   protocol.CodeReservedSubdomain,
		"api":                   protocol.CodeReservedSubdomain,
		"admin":                 protocol.CodeReservedSubdomain,
	} {
		var refusal *protocol.Error
		if err := validateName(name); !errors.As(err, &refusal) || refusal.Code != code {
			t.Errorf("%q: got %v, want %s", name, err, code)
		}
	}
}
