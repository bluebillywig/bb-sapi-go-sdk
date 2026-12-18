package sapi

import (
	"strconv"
	"time"
)

// RPCTokenHeader is the request header that carries the rpctoken.
const RPCTokenHeader = "rpctoken"

// DefaultTokenWindow is the validity window of a token in seconds.
const DefaultTokenWindow = 120

// Authenticator produces the authentication headers for one SAPI request.
type Authenticator interface {
	Authenticate() map[string]string
}

// RPCTokenAuthenticator signs requests with a time-based rpctoken
// "<id>-<hex HMAC-SHA1(counter, secret)>", counter = unix seconds / window.
// Its String and GoString methods never reveal the secret.
type RPCTokenAuthenticator struct {
	tokenID      int64
	sharedSecret string
	window       int64
	now          func() time.Time
}

// NewRPCTokenAuthenticator returns an authenticator for the token id and
// shared secret with the default 120 second window.
func NewRPCTokenAuthenticator(tokenID int64, sharedSecret string) *RPCTokenAuthenticator {
	return &RPCTokenAuthenticator{tokenID: tokenID, sharedSecret: sharedSecret, window: DefaultTokenWindow, now: time.Now}
}

// WithWindow returns a copy with another window in seconds (minimum 1).
func (a *RPCTokenAuthenticator) WithWindow(seconds int64) *RPCTokenAuthenticator {
	c := *a
	c.window = max(seconds, 1)
	return &c
}

// WithClock returns a copy that reads the time from now (for tests).
func (a *RPCTokenAuthenticator) WithClock(now func() time.Time) *RPCTokenAuthenticator {
	c := *a
	c.now = now
	return &c
}

// TokenID returns the id part of the token.
func (a *RPCTokenAuthenticator) TokenID() int64 { return a.tokenID }

// Authenticate returns the single header {"rpctoken": "<id>-<hex>"}.
func (a *RPCTokenAuthenticator) Authenticate() map[string]string {
	token := HOTPByTime(a.sharedSecret, a.window, a.now().Unix())
	return map[string]string{RPCTokenHeader: strconv.FormatInt(a.tokenID, 10) + "-" + token}
}

// String hides the secret.
func (a RPCTokenAuthenticator) String() string {
	return "sapi.RPCTokenAuthenticator{id:" + strconv.FormatInt(a.tokenID, 10) + "}"
}

// GoString hides the secret.
func (a RPCTokenAuthenticator) GoString() string { return a.String() }

// NoAuth is an Authenticator that adds nothing (anonymous access).
type NoAuth struct{}

// Authenticate returns no headers.
func (NoAuth) Authenticate() map[string]string { return nil }
