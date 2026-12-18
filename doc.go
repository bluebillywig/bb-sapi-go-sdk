// Package sapi is a client for the Blue Billywig SAPI.
//
// It is written from the public specification (the public Node SDK and its
// test vectors) and uses the standard library only.
//
// Rules the package keeps:
//
//   - Errors from the transport never carry a URL, a query string or a token:
//     the text of a *url.Error is dropped and replaced by a fixed description.
//   - The package never logs and never writes to stdout or stderr.
//   - The rpctoken is attached to requests for the SAPI origin only; a
//     presigned storage URL on another origin never receives it.
//   - JSON is decoded with json.Number (no float64 surprises) and encoded
//     without HTML escaping.
package sapi
