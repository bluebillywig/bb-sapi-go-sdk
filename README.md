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
  `AbortTusUpload`); every call sends `Tus-Resumable: 1.0.0`. Presigned URLs
  are `SignedURL` values that print as `[redacted]`; call `Reveal()` where the
  URL is needed.
- Commonclip: `GetCommonClip`, `GetClipInfo`, `UpdateCommonClip`,
  `PublishCommonClip`.

## Rules

- Transport errors never carry a URL: the text of the standard library's
  `*url.Error` is dropped.
- The SDK never logs and never prints (a test checks the imports).
- JSON is decoded with `UseNumber` and encoded without HTML escaping.
- Tests use `httptest`; a test asserts that no error, `String()` or log line
  contains a presigned URL or a token.

## Not ported yet

See the list in the S0 pull request; the rest of the Node SDK follows after
bb-mcp's slice S1.

## Development

```sh
go vet ./... && go test -race ./...
golangci-lint run   # v2, default: standard
```

MIT, see `LICENSE`.
