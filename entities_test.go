package sapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"testing"
)

var entityServices = []struct {
	name string
	path string
	get  func(*Client) *EntityService
}{
	{"playlists", "/sapi/playlist", (*Client).Playlists},
	{"channels", "/sapi/channel", (*Client).Channels},
	{"playouts", "/sapi/playout", (*Client).Playouts},
}

func TestEntityRequests(t *testing.T) {
	ctx := context.Background()
	calls := []struct {
		name string
		do   func(*EntityService) error
		meth string
		path string
		body string
	}{
		{"get", func(s *EntityService) error { _, err := s.Get(ctx, "42"); return err }, "GET", "/42", ""},
		{"get escapes the id", func(s *EntityService) error { _, err := s.Get(ctx, "a/b"); return err }, "GET", "/a/b", ""},
		{"create", func(s *EntityService) error {
			_, err := s.Create(ctx, map[string]any{"title": "a<b"})
			return err
		}, "PUT", "", `{"title":"a<b"}`},
		{"create without props", func(s *EntityService) error { _, err := s.Create(ctx, nil); return err }, "PUT", "", `{}`},
		{"update sends the id", func(s *EntityService) error {
			_, err := s.Update(ctx, "42", map[string]any{"status": "draft"})
			return err
		}, "PUT", "/42", `{"id":"42","status":"draft"}`},
		{"update replaces another id", func(s *EntityService) error {
			_, err := s.Update(ctx, "42", map[string]any{"id": 7})
			return err
		}, "PUT", "/42", `{"id":"42"}`},
		{"update without props", func(s *EntityService) error { _, err := s.Update(ctx, "42", nil); return err }, "PUT", "/42", `{"id":"42"}`},
		{"delete", func(s *EntityService) error { return s.Delete(ctx, "42") }, "DELETE", "/42", ""},
	}
	for _, svc := range entityServices {
		for _, tt := range calls {
			t.Run(svc.name+"/"+tt.name, func(t *testing.T) {
				c, got := tusServer(t, 200, `{"id":"42"}`)
				if err := tt.do(svc.get(c)); err != nil {
					t.Fatal(err)
				}
				if len(*got) != 1 {
					t.Fatalf("%d requests", len(*got))
				}
				g := (*got)[0]
				if g.method != tt.meth || g.path != svc.path+tt.path || g.rawQuery != "" || g.body != tt.body {
					t.Fatalf("got %s %s?%s %s", g.method, g.path, g.rawQuery, g.body)
				}
			})
		}
	}
}

func TestEntityUpdateLeavesPropsAlone(t *testing.T) {
	c, _ := tusServer(t, 200, `{"id":"42"}`)
	props := map[string]any{"title": "T"}
	if _, err := c.Playlists().Update(context.Background(), "42", props); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(props, map[string]any{"title": "T"}) {
		t.Fatalf("props changed: %v", props)
	}
}

func TestEntityRefusedBeforeSending(t *testing.T) {
	ctx := context.Background()
	c, got := tusServer(t, 200, `{"id":"42"}`)
	s := c.Playlists()
	for _, id := range []string{"", ".", ".."} {
		_, getErr := s.Get(ctx, id)
		_, updateErr := s.Update(ctx, id, nil)
		for name, err := range map[string]error{"get": getErr, "update": updateErr, "delete": s.Delete(ctx, id)} {
			if !errors.Is(err, ErrInvalidID) {
				t.Errorf("%s %q: %v", name, id, err)
			}
		}
	}
	if _, err := s.Create(ctx, map[string]any{"id": "42", "title": "T"}); !errors.Is(err, ErrIDInCreate) {
		t.Errorf("create with an id: %v", err)
	}
	if len(*got) != 0 {
		t.Fatalf("%d requests were sent", len(*got))
	}
}

func TestEntityListQuery(t *testing.T) {
	extra := map[string]string{"q": "x", "limit": "999"}
	tests := []struct {
		name string
		opts ListOptions
		want url.Values
	}{
		{"defaults", ListOptions{}, url.Values{"limit": {"15"}, "offset": {"0"}, "sort": {"createddate desc"}}},
		{"negative values", ListOptions{Limit: -1, Offset: -1}, url.Values{"limit": {"15"}, "offset": {"0"}, "sort": {"createddate desc"}}},
		{"all set", ListOptions{Limit: 5, Offset: 10, Sort: "title asc", Query: extra}, url.Values{"limit": {"5"}, "offset": {"10"}, "sort": {"title asc"}, "q": {"x"}}},
	}
	for _, svc := range entityServices {
		for _, tt := range tests {
			t.Run(svc.name+"/"+tt.name, func(t *testing.T) {
				c, got := tusServer(t, 200, `{"numfound":0,"items":[]}`)
				if _, err := svc.get(c).List(context.Background(), tt.opts); err != nil {
					t.Fatal(err)
				}
				g := (*got)[0]
				q, _ := url.ParseQuery(g.rawQuery)
				if g.method != "GET" || g.path != svc.path || !reflect.DeepEqual(q, tt.want) {
					t.Fatalf("got %s %s %v", g.method, g.path, q)
				}
			})
		}
	}
	if extra["limit"] != "999" || len(extra) != 2 {
		t.Fatalf("Query changed: %v", extra)
	}
}

func TestEntityListAnswer(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		found   int64
		items   int
		invalid bool
	}{
		{"two items", `{"numfound":7,"items":[{"id":"1"},{"id":2}]}`, 7, 2, false},
		{"numfound as text", `{"numfound":"7","items":[{"id":"1"}]}`, 7, 1, false},
		{"empty", `{"numfound":0,"items":[]}`, 0, 0, false},
		{"null items", `{"numfound":0,"items":null}`, 0, 0, false},
		{"no numfound", `{"offset":0}`, 0, 0, true},
		{"items is not a list", `{"numfound":1,"items":{"id":"1"}}`, 0, 0, true},
		{"item is not an object", `{"numfound":1,"items":["x"]}`, 0, 0, true},
		{"empty body", ``, 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := tusServer(t, 200, tt.body)
			res, err := c.Channels().List(context.Background(), ListOptions{})
			if tt.invalid {
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("%v %v", res, err)
				}
				return
			}
			if err != nil || res.NumFound != tt.found || res.Items == nil || len(res.Items) != tt.items {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

func TestEntityHTTPErrors(t *testing.T) {
	ctx := context.Background()
	c, _ := tusServer(t, 404, `{"body":"SECRET"}`)
	s := c.Playouts()
	_, listErr := s.List(ctx, ListOptions{})
	_, getErr := s.Get(ctx, "1")
	_, createErr := s.Create(ctx, nil)
	_, updateErr := s.Update(ctx, "1", nil)
	for name, err := range map[string]error{"list": listErr, "get": getErr, "create": createErr, "update": updateErr, "delete": s.Delete(ctx, "1")} {
		var he *HTTPError
		if !errors.As(err, &he) || he.StatusCode != 404 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		assertNoLeak(t, name, everyText(err), "SECRET")
	}
}

func TestEntityID(t *testing.T) {
	tests := []struct {
		name string
		in   map[string]any
		want string
		ok   bool
	}{
		{"string", map[string]any{"id": "42"}, "42", true},
		{"large number", map[string]any{"id": json.Number("1798039546625318")}, "1798039546625318", true},
		{"empty", map[string]any{"id": ""}, "", false},
		{"missing", map[string]any{}, "", false},
		{"nil map", nil, "", false},
		{"other type", map[string]any{"id": true}, "", false},
	}
	for _, tt := range tests {
		if got, ok := EntityID(tt.in); got != tt.want || ok != tt.ok {
			t.Errorf("%s: %q %v", tt.name, got, ok)
		}
	}
}
