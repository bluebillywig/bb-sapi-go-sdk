package sapi

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestGetCommonClipRequest(t *testing.T) {
	tests := []struct {
		name  string
		id    string
		opts  CommonClipGetOptions
		path  string
		query map[string]string // exact values; "*" means present
	}{
		{"defaults send includejobs=false", "42", CommonClipGetOptions{}, "/sapi/commonclip/42", map[string]string{"includejobs": "false"}},
		{"jobs and lang", "42", CommonClipGetOptions{IncludeJobs: true, Lang: "nl"}, "/sapi/commonclip/42", map[string]string{"includejobs": "true", "lang": "nl"}},
		{"fresh adds a unique parameter", "42", CommonClipGetOptions{Fresh: true}, "/sapi/commonclip/42", map[string]string{"includejobs": "false", "_": "*"}},
		{"id is escaped", "a b/c", CommonClipGetOptions{}, "/sapi/commonclip/a b/c", map[string]string{"includejobs": "false"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, got := tusServer(t, 200, `{"id":42,"title":"T"}`)
			obj, err := c.GetCommonClip(context.Background(), tt.id, tt.opts)
			if err != nil || obj["title"] != "T" {
				t.Fatalf("%v %v", obj, err)
			}
			g := (*got)[0]
			if g.method != "GET" || g.path != tt.path {
				t.Fatalf("%s %s", g.method, g.path)
			}
			q, _ := url.ParseQuery(g.rawQuery)
			if len(q) != len(tt.query) {
				t.Fatalf("query %v", q)
			}
			for k, v := range tt.query {
				if (v == "*" && q.Get(k) == "") || (v != "*" && q.Get(k) != v) {
					t.Fatalf("query %s = %q", k, q.Get(k))
				}
			}
		})
	}
	a, b := freshValue(), freshValue()
	if a == b || len(a) != 12 {
		t.Fatalf("fresh values %q %q", a, b)
	}
}

func TestClipInfo(t *testing.T) {
	tests := []struct {
		name string
		body string
		want ClipInfo
	}{
		{"image creative", `{"mediatype":"IMAGE","status":"draft","usetype":"commercial","title":"Logo"}`, ClipInfo{"image", "draft", "commercial", "Logo"}},
		{"empty strings are absent", `{"mediatype":"","status":"published","title":""}`, ClipInfo{Status: "published"}},
		{"wrong types are absent", `{"mediatype":5,"status":null,"title":["x"]}`, ClipInfo{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, got := tusServer(t, 200, tt.body)
			info, err := c.GetClipInfo(context.Background(), "9")
			if err != nil || info != tt.want {
				t.Fatalf("%+v %v", info, err)
			}
			if !strings.Contains((*got)[0].rawQuery, "includejobs=false") || !strings.Contains((*got)[0].rawQuery, "_=") {
				t.Fatalf("query %q", (*got)[0].rawQuery)
			}
		})
	}
}

func TestCommonClipErrors(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantHTTP int
		invalid  bool
	}{
		{"404", 404, `{}`, 404, false},
		{"403", 403, `{}`, 403, false},
		{"500", 500, `x`, 500, false},
		{"empty answer", 200, ``, 0, true},
		{"array answer", 200, `[]`, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := tusServer(t, tt.status, tt.body)
			_, err := c.GetCommonClip(context.Background(), "1", CommonClipGetOptions{})
			var he *HTTPError
			switch {
			case tt.wantHTTP != 0:
				if !errors.As(err, &he) || he.StatusCode != tt.wantHTTP {
					t.Fatalf("err = %v", err)
				}
			case tt.invalid:
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("err = %v", err)
				}
			}
		})
	}
	if _, err := New("p", nil, Options{BaseURI: "http://x.invalid"}).GetCommonClip(context.Background(), "", CommonClipGetOptions{}); err == nil {
		t.Fatal("empty id accepted")
	}
}

func TestUpdateAndPublishCommonClip(t *testing.T) {
	c, got := tusServer(t, 200, `{"id":5}`)
	if err := c.PublishCommonClip(context.Background(), "5"); err != nil {
		t.Fatal(err)
	}
	g := (*got)[0]
	if g.method != "PUT" || g.path != "/sapi/commonclip/5" || g.body != `{"status":"published"}` || g.rawQuery != "" || g.header.Get("Content-Type") != "application/json" {
		t.Fatalf("%+v", g)
	}
	if _, err := c.UpdateCommonClip(context.Background(), "5", map[string]any{"title": "a<b>"}, CommonClipWriteOptions{SoftSave: true, Lang: "de"}); err != nil {
		t.Fatal(err)
	}
	g = (*got)[1]
	if g.body != `{"title":"a<b>"}` || g.rawQuery != "lang=de&softsave=true" {
		t.Fatalf("%+v", g)
	}
	bad, _ := tusServer(t, 412, `{}`)
	if err := bad.PublishCommonClip(context.Background(), "5"); err == nil {
		t.Fatal("412 not reported")
	}
}

func TestJSONRoundTripRules(t *testing.T) {
	// Large numbers keep every digit, HTML characters are not escaped, key
	// order of the input is irrelevant for the semantic comparison below.
	in := []byte(`{"b":12345678901234567890,"a":"<x>&","c":1.50}`)
	var m map[string]any
	if err := DecodeJSON(in, &m); err != nil {
		t.Fatal(err)
	}
	out, err := EncodeJSON(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"a":"<x>&","b":12345678901234567890,"c":1.50}` {
		t.Fatalf("%s", out)
	}
	if err := DecodeJSON([]byte(`{"a":1`), &m); err == nil {
		t.Fatal("truncated JSON accepted")
	}
}
