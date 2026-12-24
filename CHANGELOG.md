# Changelog

All notable changes to this module. The API may change between minor versions
while the major version is 0.

## Unreleased

### Documentation

- The update warnings now name every field that SAPI does not keep: a channel
  needs the full object, a playout `name`, `label`, `status` and `playerid`, a
  dynamic playlist `filterType` with `filters` or `query`, a collection `items`
  of the type `MediaClipList`, and each playlist `usetype`.

## v0.2.1

### Documentation

- The playlist warning of `Playlists`, `Update` and the README said to send
  `listtype` "static". That converts a dynamic playlist or a collection. It
  now says to send the playlist's current type.

## v0.2.0

### Added

- `Client.Playlists`, `Client.Channels` and `Client.Playouts`: an
  `EntityService` with `List`, `Get`, `Create`, `Update` and `Delete`.
  `Update` always sends the id in the body, because SAPI makes a new playlist
  without it. `EntityID` reads the id of an entity.

### Changed

- `TusIDPattern` (an exported, reassignable variable) is removed; `ValidTusID`
  is the public check. Breaking for code that read or replaced the variable.
- `NormalizeETag` also rejects invalid UTF-8; its doc comment lists every rule.
- `PutTusPart` returns the new `ErrTooManyOptions` for more than one
  `PutTusPartOptions` value instead of ignoring the extras.

### Documentation

- README: "Install" replaces the private-repo section; the redaction
  limitation names the unexported-field case.

## v0.1.0

First release: `Client.Do`, rpctoken auth, error types that keep URLs and
bodies out of their text, redacting `Response`, `HTTPError` and `SignedURL`,
TUS upload sessions and `PutTusPart`, commonclip calls, `PublicationData`.
Exported helpers: `HOTPByCounter`, `HOTPByTime`, `HOTPByTimeWindow`,
`EncodeJSON`, `DecodeJSON`, `CategoryOf`, `AllOK`, `AssertAllOK`,
`FailedResponses`.
