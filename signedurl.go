package sapi

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const maxSignedURL = 4000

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

// parseSignedURL accepts a plain https URL: no white space (Unicode white
// space and U+FEFF included), no control characters, no backslash, valid
// UTF-8 and at most 4000 UTF-16 units.
func parseSignedURL(v any) (SignedURL, bool) {
	s, ok := v.(string)
	if !ok || !strings.HasPrefix(s, "https://") || len(s) == len("https://") || !utf8.ValidString(s) {
		return "", false
	}
	units := 0
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\uFEFF' || r == '\\' {
			return "", false
		}
		units += utf16.RuneLen(r)
	}
	if units > maxSignedURL {
		return "", false
	}
	return SignedURL(s), true
}
