package sapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
)

// The defaults of List, the same as in the other SAPI SDKs.
const (
	defaultListLimit = 15
	defaultListSort  = "createddate desc"
)

// ErrInvalidID is returned, before anything is sent, for an entity id that is
// empty or made of dots only ("." and ".." would change the path of the call).
var ErrInvalidID = errors.New("sapi: invalid entity id")

// ErrIDInCreate is returned, before anything is sent, when the props of a
// Create hold an "id": SAPI would save over that entity instead of making a
// new one.
var ErrIDInCreate = errors.New("sapi: the props of a create must not hold an id; use Update")

// ListOptions are the options of List. The zero value asks for the 15 newest.
type ListOptions struct {
	// Limit is the page size; zero or less means 15.
	Limit int
	// Offset is the number of entities to skip.
	Offset int
	// Sort is a field and a direction; empty means "createddate desc".
	Sort string
	// Query holds extra query parameters, for example "q" or "fq[0]". It
	// cannot replace limit, offset and sort.
	Query map[string]string
}

// ListResult is one page of entities.
type ListResult struct {
	// NumFound is the number of matches over all pages.
	NumFound int64
	// Items are the entities of this page as SAPI sends them (json.Number for
	// numbers); never nil.
	Items []map[string]any
}

// EntityService reads and writes the entities of one type. Get one from
// Client.Playlists, Client.Channels or Client.Playouts. It is safe for
// concurrent use.
//
// Entities are plain maps, so every field of SAPI can be read and written. A
// non-2xx answer is an *HTTPError.
type EntityService struct {
	c    *Client
	path string
}

// Playlists returns the service for playlists (/sapi/playlist).
//
// SAPI does not keep every field that an Update leaves out. Send these with
// every Update:
//
//   - "listtype", with the current type of the playlist ("static", "dynamic"
//     or "collection"): without it SAPI makes the playlist static.
//   - "items" for a static playlist or a collection: without it, or without
//     "listtype", the playlist loses all its items. An item is a map with "id"
//     and "type". In a static playlist the type is "MediaClip" or "Project";
//     the items of a Get leave out projects, so add those yourself. In a
//     collection it is "MediaClipList": SAPI skips items of any other type,
//     and playlists that are collections themselves.
//   - "status": without it a published playlist becomes a draft.
//   - "cat": without it the playlist loses its tags.
//   - "usetype": without it the use type becomes "editorial".
//   - "filterType" for a dynamic playlist: "filters" together with "filters",
//     or "solr" together with "query". Without them the stored query is
//     replaced.
func (c *Client) Playlists() *EntityService { return &EntityService{c, "/sapi/playlist"} }

// Channels returns the service for channels (/sapi/channel).
//
// An Update replaces all settings of the channel, not only the ones it sends:
// send the full channel from Get with your changes, or its page content is
// erased. Without "status" a published channel becomes a draft.
func (c *Client) Channels() *EntityService { return &EntityService{c, "/sapi/channel"} }

// Playouts returns the service for playouts (/sapi/playout). The status of a
// playout is "active" or "inactive", and its "label" is unique in the
// publication.
//
// Send "name", "label", "status" and "playerid" with every Update. A name,
// label or status that is left out becomes empty, and the player is reset to
// the default player.
func (c *Client) Playouts() *EntityService { return &EntityService{c, "/sapi/playout"} }

// List returns one page of entities.
func (s *EntityService) List(ctx context.Context, o ListOptions) (*ListResult, error) {
	q := maps.Clone(o.Query)
	if q == nil {
		q = map[string]string{}
	}
	if o.Limit <= 0 {
		o.Limit = defaultListLimit
	}
	if o.Sort == "" {
		o.Sort = defaultListSort
	}
	q["limit"] = strconv.Itoa(o.Limit)
	q["offset"] = strconv.Itoa(max(o.Offset, 0))
	q["sort"] = o.Sort
	body, err := s.c.getObject(ctx, s.path, q)
	if err != nil {
		return nil, err
	}
	// SAPI answers 200 without numfound when it cannot read a filter; that
	// must not look like an empty library.
	n, ok := wholeNumber(body["numfound"])
	if !ok {
		return nil, fmt.Errorf("%w: not a list", ErrInvalidResponse)
	}
	res := &ListResult{NumFound: n, Items: []map[string]any{}}
	switch items := body["items"].(type) {
	case nil:
	case []any:
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%w: not a list of entities", ErrInvalidResponse)
			}
			res.Items = append(res.Items, m)
		}
	default:
		return nil, fmt.Errorf("%w: not a list of entities", ErrInvalidResponse)
	}
	return res, nil
}

// Get returns one entity.
func (s *EntityService) Get(ctx context.Context, id string) (map[string]any, error) {
	path, err := s.idPath(id)
	if err != nil {
		return nil, err
	}
	return s.c.getObject(ctx, path, nil)
}

// Create makes a new entity and returns it as saved; EntityID gives its id.
// Props with an "id" are refused with ErrIDInCreate.
func (s *EntityService) Create(ctx context.Context, props map[string]any) (map[string]any, error) {
	if _, ok := props["id"]; ok {
		return nil, ErrIDInCreate
	}
	if props == nil {
		props = map[string]any{}
	}
	return s.c.sendObject(ctx, http.MethodPut, s.path, nil, props)
}

// Update saves props on an existing entity and returns it as saved. SAPI does
// not keep every field that is not in props. A channel needs the full object
// from Get with your changes. For playlists and playouts, see Playlists and
// Playouts for the fields to send every time.
//
// The id is always sent in the body too (an "id" in props is replaced),
// because SAPI makes a new playlist when the body has none. props itself is
// not changed.
func (s *EntityService) Update(ctx context.Context, id string, props map[string]any) (map[string]any, error) {
	path, err := s.idPath(id)
	if err != nil {
		return nil, err
	}
	body := make(map[string]any, len(props)+1)
	maps.Copy(body, props)
	body["id"] = id
	return s.c.sendObject(ctx, http.MethodPut, path, nil, body)
}

// Delete removes one entity.
func (s *EntityService) Delete(ctx context.Context, id string) error {
	path, err := s.idPath(id)
	if err != nil {
		return err
	}
	resp, err := s.c.Do(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	return resp.AssertOK()
}

func (s *EntityService) idPath(id string) (string, error) {
	if strings.Trim(id, ".") == "" {
		return "", ErrInvalidID
	}
	return s.path + "/" + escapeComponent(id), nil
}

// EntityID returns the id of a decoded entity. SAPI sends it as a string or as
// a number, depending on the route.
func EntityID(entity map[string]any) (string, bool) {
	switch id := entity["id"].(type) {
	case string:
		return id, id != ""
	case json.Number:
		return id.String(), id != ""
	}
	return "", false
}
