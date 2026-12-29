// Package protocol defines the messages the burrow client and server exchange
// on the control stream, the first yamux stream of every session.
//
// Messages are JSON values written back to back. The client sends one Hello,
// the server answers with one Welcome, and the stream then stays open so the
// server can push RequestEvents for the client's live log.
package protocol

import (
	"fmt"
	"time"
)

// Version is bumped on incompatible changes to the handshake or stream usage.
const Version = 1

// ControlPrefix starts every path the server keeps for itself. In single-host
// mode the tunnelled app shares the address, so the name has to be one that no
// app is likely to use.
const ControlPrefix = "/_burrow/"

// ConnectPath is the server's WebSocket endpoint.
const ConnectPath = ControlPrefix + "connect"

// GuestPath is where the owner manages the guest token. Requests carry the
// owner's token as a bearer token, and every answer is a GuestReply.
const GuestPath = ControlPrefix + "guest"

// GuestRequest is the body of a POST to GuestPath.
type GuestRequest struct {
	// Seconds is how long the token lasts.
	Seconds int64 `json:"seconds"`
}

// GuestReply describes the state after the request.
type GuestReply struct {
	// Token is set only in the answer that creates it.
	Token string `json:"token,omitempty"`
	// Expires is zero if there is no guest token.
	Expires   time.Time `json:"expires,omitzero"`
	OwnerLive bool      `json:"owner_live"`
	GuestLive bool      `json:"guest_live"`
	Error     *Error    `json:"error,omitempty"`
}

// MaxHelloBytes bounds what an as yet unauthenticated peer can make the server
// buffer.
const MaxHelloBytes = 8 << 10

// Hello is the client's opening message.
type Hello struct {
	Version int    `json:"version"`
	Token   string `json:"token"`
	// Subdomain is the requested name. Empty asks the server to pick one.
	Subdomain string `json:"subdomain,omitempty"`
	// Instance is a random ID the client process keeps across reconnects. It
	// lets the process take its name back from its own dead connection, while a
	// second process using the same token is refused.
	Instance string `json:"instance,omitempty"`
	// HostHeader, if set, replaces the visitor's Host header in requests to the
	// local app. Some dev servers reject hosts they do not know.
	HostHeader string `json:"host_header,omitempty"`
}

// Welcome is the server's answer. Exactly one of Error and URL is set.
type Welcome struct {
	URL       string `json:"url,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
	Error     *Error `json:"error,omitempty"`
}

// RequestEvent describes one finished public request.
//
// The server reports these because it alone sees every outcome, including
// requests that never reach the client, and because the client can then remain
// a plain byte pipe.
type RequestEvent struct {
	Method   string        `json:"method"`
	Path     string        `json:"path"`
	Status   int           `json:"status"`
	Duration time.Duration `json:"duration_ns"`
}

// ErrorCode lets the client react to a refusal without parsing prose.
type ErrorCode string

const (
	CodeBadRequest         ErrorCode = "bad_request"
	CodeUnsupportedVersion ErrorCode = "unsupported_version"
	CodeUnauthorized       ErrorCode = "unauthorized"
	CodeTokenExpired       ErrorCode = "token_expired"
	CodeInvalidSubdomain   ErrorCode = "invalid_subdomain"
	CodeReservedSubdomain  ErrorCode = "reserved_subdomain"
	CodeTooManyTunnels     ErrorCode = "too_many_tunnels"
	CodeSubdomainInUse     ErrorCode = "subdomain_in_use"
	CodeOwnerActive        ErrorCode = "owner_active"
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
