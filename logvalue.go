package sapi

import "log/slog"

// This file only implements slog.LogValuer, so that a logger given one of
// these values writes a redacted form. The SDK itself never logs.

// LogValue redacts the response (no URL, headers or body).
func (r Response) LogValue() slog.Value { return slog.StringValue(r.String()) }

// LogValue redacts the error (no body).
func (e HTTPError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// LogValue redacts the URL.
func (u SignedURL) LogValue() slog.Value { return slog.StringValue("[redacted]") }

// LogValue gives the token id only.
func (a RPCTokenAuthenticator) LogValue() slog.Value { return slog.StringValue(a.String()) }
