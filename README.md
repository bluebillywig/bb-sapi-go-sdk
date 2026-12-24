# bb-sapi-go-sdk

Go client for the Blue Billywig SAPI, a port of the public
[bb-sapi-node-sdk](https://github.com/bluebillywig/bb-sapi-node-sdk).
Standard library only. Status: v0.x (the API may change between minor
versions); see "Not ported yet".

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

## What is in this release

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
- Playlists, channels and playouts: `List`, `Get`, `Create`, `Update` and
  `Delete`, see below.

## Playlists, channels and playouts

`Client.Playlists()`, `Client.Channels()` and `Client.Playouts()` have the same
methods. Entities are plain maps, so every SAPI field can be used.

```go
page, err := c.Playlists().List(ctx, sapi.ListOptions{Limit: 50})
// page.NumFound, page.Items

playlist, err := c.Playlists().Create(ctx, map[string]any{
	"title": "My playlist", "status": "published", "listtype": "static",
	"items": []any{map[string]any{"id": "123", "type": "MediaClip"}},
})
id, _ := sapi.EntityID(playlist)

playlist, err = c.Playlists().Get(ctx, id)
playlist, err = c.Playlists().Update(ctx, id, map[string]any{
	"title": "New title", "status": "published", "listtype": "static", // see the warning below
	"usetype": "editorial", "cat": []any{"news"}, // all tags of the playlist
	"items": []any{map[string]any{"id": "123", "type": "MediaClip"}},
})
err = c.Playlists().Delete(ctx, id)
```

A non-2xx answer is an `*sapi.HTTPError`.

**Warning:** SAPI does not keep every field that an `Update` leaves out:

- Playlists: send `listtype` with the playlist's current type (`static`,
  `dynamic` or `collection`). Without it SAPI makes the playlist static.
- Static playlists and collections: without `items`, or without `listtype`, the
  playlist loses all its items. `Create` needs both as well.
- Items of a static playlist have the `type` `MediaClip` or `Project`. The
  `items` of a `Get` leave out projects, so add those yourself.
- Items of a collection have the `type` `MediaClipList`. SAPI skips items of any
  other type, and playlists that are collections themselves.
- Dynamic playlists: send `filterType` `filters` with `filters`, or `solr` with
  `query`. Without them the stored query is replaced.
- Playlists: without `cat`, the playlist loses its tags. Without `usetype`, its
  use type becomes `editorial`.
- Channels: send the full channel from `Get` with your changes. An `Update`
  replaces all settings, so one with only `name` and `status` erases the page
  content.
- Playouts: send `name`, `label`, `status` and `playerid`. A name, label or
  status that is left out becomes empty, and the player is reset to the default
  player.
- Playlists and channels: without `status`, a published one becomes a draft.

`Update` always puts the id in the body, because SAPI makes a new playlist when
it is missing there. `Create` refuses props with an `id` for the same reason.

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

Media clips (list, create, delete), subtitles, thumbnail URLs and the filterset
builder of the Node SDK. Use `Client.Do` with the paths of the
[SAPI reference](https://support.bluebillywig.com/sapi-reference-guide/sapi-getting-started/)
for those.

## Known limitations

- `Response` keeps the request URL in an unexported field. The standard
  printers and the redaction methods hide it, but a printer that reads
  unexported fields through reflection and unsafe (spew style) can show it.
  Do not feed a `Response` to such a printer. The same holds for a `Response`
  or `SignedURL` held in an unexported field of your own struct: `fmt` cannot
  call `Format` on an unexported field and prints it raw. No SDK type exposes
  one that way; keep them in exported fields or print them yourself.
- A 3xx answer from a cross-origin request (a presigned URL) is returned as it
  is, and its `Location` header, which can be presigned, is in `Headers`. The
  redirect is never followed.
- `PublicationData` returns a deep copy of maps and slices; numbers are
  `json.Number`.
- `PutTusPart` uses the client's timeout unless `PutTusPartOptions.Timeout`
  says otherwise. The Node SDK disables the timeout for part PUTs; pass a
  negative value to do the same; more than one options value is refused with
  `ErrTooManyOptions`.

## Install

```sh
go get github.com/bluebillywig/bb-sapi-go-sdk@v0.2.0
```

## Development

```sh
go vet ./... && go test -race ./...
golangci-lint run   # v2.14, default: standard
```

MIT, see `LICENSE`.
