package sapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// escapeComponent escapes one path segment, like encodeURIComponent.
func escapeComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// wholeNumber reads an integer from a decoded JSON value: a json.Number, a
// float64 or a numeric string, as SAPI sends them. Integer-valued forms such
// as 5242880.0 or 5e6 are accepted; fractions and values beyond 2^53 are not.
func wholeNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		return wholeFromText(string(n))
	case float64:
		return wholeFromFloat(n)
	case string:
		return wholeFromText(strings.TrimSpace(n))
	}
	return 0, false
}

func wholeFromText(s string) (int64, bool) {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i, true
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return wholeFromFloat(f)
}

func wholeFromFloat(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || math.Abs(f) > 1<<53 {
		return 0, false
	}
	return int64(f), true
}

// nonEmptyString returns v when it is a non-empty string.
func nonEmptyString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok && s != ""
}

// freshValue is a unique value for a query parameter, so that a CDN in front
// of SAPI cannot answer a read from a cached copy.
func freshValue() string {
	var b [9]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
