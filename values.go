package sapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// escapeComponent escapes one path segment, like encodeURIComponent.
func escapeComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

var plainNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// wholeNumber reads an integer from a decoded JSON value: a json.Number, a
// float64 or a numeric string, as SAPI sends them.
//
//   - Digits only ("5242880", "-3"): exact, whatever the size, as long as it
//     fits an int64.
//   - Any other form ("5242880.0", "5e6"): must be integer-valued and at most
//     2^53 in magnitude, because it goes through a float64.
//   - Hex, hex floats, underscores, "inf", "nan" and signs other than "-" are
//     refused.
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
	if !plainNumber.MatchString(s) {
		return 0, false
	}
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

// deepCopy copies the maps and slices of a decoded JSON value; numbers
// (json.Number), strings, booleans and nil are immutable and shared.
func deepCopy(v map[string]any) map[string]any {
	if v == nil {
		return nil
	}
	out := make(map[string]any, len(v))
	for k, x := range v {
		out[k] = deepCopyValue(x)
	}
	return out
}

func deepCopyValue(x any) any {
	switch t := x.(type) {
	case map[string]any:
		return deepCopy(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = deepCopyValue(e)
		}
		return out
	default:
		return x
	}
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
