# bb-sapi-go-sdk

Go client for the Blue Billywig SAPI, a port of the public
[bb-sapi-node-sdk](https://github.com/bluebillywig/bb-sapi-node-sdk).
Standard library only. Status: slice S0 (core); see "Not ported yet".

```go
import sapi "github.com/bluebillywig/bb-sapi-go-sdk"

c := sapi.NewWithRPCToken("my-publication", tokenID, sharedSecret, sapi.Options{})
resp, err := c.Do(ctx, "GET", "/sapi/mediaclip", &sapi.RequestOptions{
	Query: map[string]string{"limit": "15", "sort": "createddate desc"},
})
if err != nil { /* *sapi.ConnectionError: no URL, query or token in its text */ }
if err := resp.AssertOK(); err != nil { /* *sapi.HTTPError */ }
obj, err := resp.JSONObject() // json.Number for numbers
```

## What is in S0

- `Client.Do`: requests and responses, per-request timeout, body size cap.
- rpctoken auth (`NewRPCTokenAuthenticator`, `HOTPByCounter`, `HOTPByTime`):
  token `<id>-<hex HMAC-SHA1(8-byte big-endian counter, secret)>`, counter =
  unix seconds / 120. The token is attached to the SAPI origin only, never to a
  presigned storage URL, and is dropped on a redirect to another origin.
- Errors: `HTTPError` (status category, body kept out of the text),
  `ConnectionError` (fixed text, `errors.Is` with `context.DeadlineExceeded`
  and `context.Canceled`).
- TUS upload sessions (`StartTusUpload`, `SignTusPart`, `CompleteTusUpload`,
  `AbortTusUpload`, and `PutTusPart` for the part PUT to storage: no token, no
  redirects, ETag returned without quotes); every session call sends
  `Tus-Resumable: 1.0.0`. ETags are normalised and validated before a complete.
  Presigned URLs are `SignedURL` values that print as `[redacted]`; call
  `Reveal()` where the URL is needed.
- Commonclip: `GetCommonClip`, `GetClipInfo`, `UpdateCommonClip`,
  `PublishCommonClip`.

## Rules

- Transport errors never carry a URL: the text of the standard library's
  `*url.Error` is dropped.
- `Response`, `HTTPError` and `SignedURL` print, marshal and log as redacted
  text (status only); the body stays reachable through the field.
- Redirects are followed only inside the SAPI origin, without a Referer; a
  request to another origin (a presigned URL) never follows one.
- The SDK never logs and never prints (a test checks the imports;
  `logvalue.go` only implements `slog.LogValuer`).
- JSON is decoded with `UseNumber` and encoded without HTML escaping.
- Tests use `httptest`; a test asserts that no error, `String()` or log line
  contains a presigned URL or a token.

## Not ported yet

See the list in the S0 pull request; the rest of the Node SDK follows after
bb-mcp's slice S1.

## Known limitations

- `Response` keeps the request URL in an unexported field. The standard
  printers and the redaction methods hide it, but a printer that reads
  unexported fields through reflection and unsafe (spew style) can show it.
  Do not feed a `Response` to such a printer.
- A 3xx answer from a cross-origin request (a presigned URL) is returned as it
  is, and its `Location` header, which can be presigned, is in `Headers`. The
  redirect is never followed.
- `PublicationData` returns a deep copy of maps and slices; numbers are
  `json.Number`.
- `PutTusPart` uses the client's timeout unless `PutTusPartOptions.Timeout`
  says otherwise. The Node SDK disables the timeout for part PUTs; pass a
  negative value to do the same.

## Using this module from a private repo

While this repository is private, a project that imports it (bb-mcp, from
slice S1) needs, and this repository itself does not:

- `GOPRIVATE=github.com/bluebillywig/*` so that the Go tool does not ask the
  public proxy and checksum database for it;
- a token that can read this repository (for `git` over HTTPS, for example a
  `~/.netrc` or `url.<base>.insteadOf` entry), as a secret in the consumer's CI
  and as a build secret (not a build argument) in its Docker build;
- a tagged release, no `replace` directive.

This repository has no private dependencies, so its own CI
(`.github/workflows/ci.yaml`) needs no secret.

## Development

```sh
go vet ./... && go test -race ./...
golangci-lint run   # v2.14, default: standard
```

MIT, see `LICENSE`.
