// Package protocol defines the messages the burrow client and server exchange
// on the control stream, the first yamux stream of every session.
//
// Messages are JSON values written back to back. The client sends one Hello,
// the server answers with one Welcome, and the stream then stays open so the
// server can push RequestEvents for the client's live log.
package protocol

import "fmt"

// Version is bumped on incompatible changes to the handshake or stream usage.
const Version = 1

// ConnectPath is the server's WebSocket endpoint.
const ConnectPath = "/connect"

// MaxHelloBytes bounds what an as yet unauthenticated peer can make the server
// buffer.
const MaxHelloBytes = 8 << 10

// Hello is the client's opening message.
type Hello struct {
	Version int `json:"version"`
	// Subdomain is the requested name. Empty asks the server to pick one.
	Subdomain string `json:"subdomain,omitempty"`
}

// Welcome is the server's answer. Exactly one of Error and URL is set.
type Welcome struct {
	URL       string `json:"url,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
	Error     *Error `json:"error,omitempty"`
}

// ErrorCode lets the client react to a refusal without parsing prose.
type ErrorCode string

const (
	CodeBadRequest         ErrorCode = "bad_request"
	CodeUnsupportedVersion ErrorCode = "unsupported_version"
	CodeSubdomainInUse     ErrorCode = "subdomain_in_use"
	CodeInternal           ErrorCode = "internal"
)

// Error is a refusal sent by the server.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%s)", e.Message, e.Code) }

// Errorf builds an Error with a formatted message.
func Errorf(code ErrorCode, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
