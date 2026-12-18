package sapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
)

// StatusCategory is the class of an HTTP status code.
type StatusCategory int

// The categories of HTTP status codes.
const (
	CategoryUnknown StatusCategory = iota
	CategoryInformational
	CategorySuccessful
	CategoryRedirection
	CategoryClientError
	CategoryServerError
)

// String returns the category name.
func (c StatusCategory) String() string {
	switch c {
	case CategoryInformational:
		return "Informational"
	case CategorySuccessful:
		return "Successful"
	case CategoryRedirection:
		return "Redirection"
	case CategoryClientError:
		return "ClientError"
	case CategoryServerError:
		return "ServerError"
	default:
		return "Unknown"
	}
}

// CategoryOf returns the category of an HTTP status code.
func CategoryOf(status int) StatusCategory {
	switch {
	case status >= 100 && status <= 199:
		return CategoryInformational
	case status >= 200 && status <= 299:
		return CategorySuccessful
	case status >= 300 && status <= 399:
		return CategoryRedirection
	case status >= 400 && status <= 499:
		return CategoryClientError
	case status >= 500 && status <= 599:
		return CategoryServerError
	default:
		return CategoryUnknown
	}
}

// HTTPError is a response with a status outside 2xx. Its text holds the
// status only; the body is available in Body but is never part of the text.
type HTTPError struct {
	StatusCode int
	Status     string // the reason phrase, e.g. "Not Found"
	Category   StatusCategory
	Body       string
}

// Error returns "sapi: HTTP <code> <reason>".
func (e HTTPError) Error() string {
	s := "sapi: HTTP " + strconv.Itoa(e.StatusCode)
	if e.Status != "" {
		s += " " + e.Status
	}
	return s
}

// GoString returns the same text as Error, so %#v shows no body.
func (e HTTPError) GoString() string { return e.Error() }

// Format writes the Error text for every verb, so no verb shows the body.
func (e HTTPError) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, e.Error()) }

// MarshalJSON leaves the body out.
func (e HTTPError) MarshalJSON() ([]byte, error) {
	return EncodeJSON(struct {
		StatusCode int    `json:"status_code"`
		Status     string `json:"status"`
		Category   string `json:"category"`
	}{e.StatusCode, e.Status, e.Category.String()})
}

// IsClientError reports a 4xx status.
func (e HTTPError) IsClientError() bool { return e.Category == CategoryClientError }

// IsServerError reports a 5xx status.
func (e HTTPError) IsServerError() bool { return e.Category == CategoryServerError }

// ConnectionError is a request that got no response: network failure,
// timeout or cancellation. Its text is a fixed description and never carries
// the URL, the query or the underlying error text, because that text of the
// standard library names the full request URL.
type ConnectionError struct {
	// Kind is a fixed word: "timeout", "canceled", "dns", "refused",
	// "reset", "tls", "redirect", "body" or "network".
	Kind string
	// ctx is context.DeadlineExceeded or context.Canceled when that was the
	// cause, so errors.Is works; nothing else of the cause is kept.
	ctx error
}

// Error returns a fixed description.
func (e *ConnectionError) Error() string {
	switch e.Kind {
	case "timeout":
		return "sapi: request timed out"
	case "canceled":
		return "sapi: request canceled"
	default:
		return "sapi: request failed (" + e.Kind + ")"
	}
}

// Unwrap returns context.DeadlineExceeded or context.Canceled when one of
// them was the cause, otherwise nil.
func (e *ConnectionError) Unwrap() error { return e.ctx }

// Timeout reports whether the request timed out.
func (e *ConnectionError) Timeout() bool { return e.Kind == "timeout" }

// connectionError classifies a transport error into a ConnectionError without
// keeping its text.
func connectionError(err error, ctxErr error) *ConnectionError {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctxErr, context.DeadlineExceeded):
		return &ConnectionError{Kind: "timeout", ctx: context.DeadlineExceeded}
	case errors.Is(err, context.Canceled) || errors.Is(ctxErr, context.Canceled):
		return &ConnectionError{Kind: "canceled", ctx: context.Canceled}
	}
	var dns *net.DNSError
	var unknownAuthority x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	var recordHdr tls.RecordHeaderError
	var netErr net.Error
	switch {
	case errors.As(err, &dns):
		return &ConnectionError{Kind: "dns"}
	case errors.Is(err, syscall.ECONNREFUSED):
		return &ConnectionError{Kind: "refused"}
	case errors.Is(err, syscall.ECONNRESET):
		return &ConnectionError{Kind: "reset"}
	case errors.As(err, &unknownAuthority), errors.As(err, &certInvalid), errors.As(err, &hostErr), errors.As(err, &recordHdr):
		return &ConnectionError{Kind: "tls"}
	case errors.Is(err, errRedirect):
		return &ConnectionError{Kind: "redirect"}
	case errors.As(err, &netErr) && netErr.Timeout():
		return &ConnectionError{Kind: "timeout", ctx: context.DeadlineExceeded}
	default:
		return &ConnectionError{Kind: "network"}
	}
}

var errRedirect = errors.New("too many redirects")

// ErrBodyTooLarge is returned when a response body exceeds the client's limit.
var ErrBodyTooLarge = errors.New("sapi: response body too large")

// ErrInvalidResponse is returned (wrapped) when a response body is not what
// the caller asked for, for example not a JSON object.
var ErrInvalidResponse = errors.New("sapi: invalid response body")
