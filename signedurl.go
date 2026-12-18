package sapi

import (
	"fmt"
	"regexp"
)

const maxSignedURL = 4000

var plainHTTPSURL = regexp.MustCompile(`^https://[^\s\\]+$`)

// SignedURL is a presigned storage URL. It is a credential: printing it,
// formatting it, logging it or marshalling it to JSON or text gives
// "[redacted]". Reveal returns the value for the one place that needs it,
// such as the PUT of a part or a tool result meant for the uploader.
type SignedURL string

// Reveal returns the URL.
func (u SignedURL) Reveal() string { return string(u) }

// String returns "[redacted]".
func (u SignedURL) String() string { return "[redacted]" }

// GoString returns "[redacted]".
func (u SignedURL) GoString() string { return "[redacted]" }

// Format writes "[redacted]" for every verb.
func (u SignedURL) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("[redacted]")) }

// MarshalText returns "[redacted]" (also used by encoding/json).
func (u SignedURL) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

// parseSignedURL accepts a plain https URL of sane length.
func parseSignedURL(v any) (SignedURL, bool) {
	s, ok := v.(string)
	if !ok || len(s) > maxSignedURL || !plainHTTPSURL.MatchString(s) {
		return "", false
	}
	return SignedURL(s), true
}
