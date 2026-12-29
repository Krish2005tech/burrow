package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/krish2005tech/burrow/internal/protocol"
)

// GuestStatus asks the server about the guest token.
func GuestStatus(ctx context.Context, server, token string) (protocol.GuestReply, error) {
	return guestCall(ctx, http.MethodGet, server, token, nil)
}

// CreateGuest makes a guest token that lasts for ttl. It cancels any earlier one.
func CreateGuest(ctx context.Context, server, token string, ttl time.Duration) (protocol.GuestReply, error) {
	return guestCall(ctx, http.MethodPost, server, token, protocol.GuestRequest{Seconds: int64(ttl / time.Second)})
}

// RevokeGuest cancels the guest token and cuts its tunnel.
func RevokeGuest(ctx context.Context, server, token string) (protocol.GuestReply, error) {
	return guestCall(ctx, http.MethodDelete, server, token, nil)
}

func guestCall(ctx context.Context, method, server, token string, body any) (reply protocol.GuestReply, err error) {
	// Reuses the check that keeps tokens off unencrypted connections.
	endpoint, err := endpointURL(server)
	if err != nil {
		return reply, err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return reply, err
	}
	u.Scheme = map[string]string{"wss": "https", "ws": "http"}[u.Scheme]
	u.Path = u.Path[:len(u.Path)-len(protocol.ConnectPath)] + protocol.GuestPath

	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return reply, err
		}
		payload = bytes.NewReader(data)
	}
	ctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), payload)
	if err != nil {
		return reply, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// A redirect could carry the token to plain HTTP.
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		return reply, fmt.Errorf("contacting server: %w", err)
	}
	defer resp.Body.Close()
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply) != nil {
		return reply, fmt.Errorf("server answered %s, is this a burrow server?", resp.Status)
	}
	if reply.Error != nil {
		return reply, reply.Error
	}
	if resp.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("server answered %s", resp.Status)
	}
	return reply, nil
}
