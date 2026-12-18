package sapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixedAuth struct{}

func (fixedAuth) Authenticate() map[string]string {
	return map[string]string{"rpctoken": "TOKEN-VALUE"}
}

type seen struct {
	method, path, rawQuery, body string
	header                       http.Header
	contentLength                int64
}

func recorder(t *testing.T, status int, reply string) (*httptest.Server, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Clone(), r.ContentLength})
		w.Header().Set("ETag", `"abc"`)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestDoRequestShape(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		opts      *RequestOptions
		wantQuery string
		wantBody  string
		wantType  string
		wantHdr   map[string]string
	}{
		{"plain get", "GET", "/sapi/mediaclip", nil, "", "", "", nil},
		{"query is sorted and escaped", "GET", "/sapi/mediaclip", &RequestOptions{Query: map[string]string{"sort": "createddate desc", "fq[0]": "status:published", "limit": "15"}}, "fq%5B0%5D=status%3Apublished&limit=15&sort=createddate+desc", "", "", nil},
		{"json body, no html escaping", "PUT", "/sapi/mediaclip/1", &RequestOptions{JSON: map[string]any{"title": "a<b>&c"}}, "", `{"title":"a<b>&c"}`, "application/json", nil},
		{"raw body keeps content-length", "PUT", "/x", &RequestOptions{Body: []byte("abc")}, "", "abc", "", nil},
		{"extra headers", "GET", "/x", &RequestOptions{Headers: map[string]string{"X-One": "1"}}, "", "", "", map[string]string{"X-One": "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, got := recorder(t, 200, `{}`)
			c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
			if _, err := c.Do(context.Background(), tt.method, tt.path, tt.opts); err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 {
				t.Fatalf("%d requests", len(*got))
			}
			g := (*got)[0]
			if g.method != tt.method || g.path != tt.path || g.rawQuery != tt.wantQuery || g.body != tt.wantBody {
				t.Fatalf("got %+v", g)
			}
			if g.header.Get("Content-Type") != tt.wantType {
				t.Fatalf("content-type %q", g.header.Get("Content-Type"))
			}
			if g.header.Get("rpctoken") != "TOKEN-VALUE" {
				t.Fatalf("rpctoken %q", g.header.Get("rpctoken"))
			}
			for k, v := range tt.wantHdr {
				if g.header.Get(k) != v {
					t.Fatalf("header %s = %q", k, g.header.Get(k))
				}
			}
			if tt.opts != nil && tt.opts.Body != nil && g.contentLength != int64(len(tt.opts.Body)) {
				t.Fatalf("content-length %d", g.contentLength)
			}
		})
	}
}

func TestDoJSONNullBody(t *testing.T) {
	srv, got := recorder(t, 200, `{}`)
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	if _, err := c.Do(context.Background(), "PUT", "/x", &RequestOptions{JSON: rawNull{}}); err != nil {
		t.Fatal(err)
	}
	if (*got)[0].body != "null" {
		t.Fatalf("body %q", (*got)[0].body)
	}
}

type rawNull struct{}

func (rawNull) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

func TestAuthOnlyForSameOrigin(t *testing.T) {
	sapiSrv, sapiGot := recorder(t, 200, `{}`)
	s3Srv, s3Got := recorder(t, 200, ``)
	tests := []struct {
		name     string
		target   func() string
		opts     RequestOptions
		wantAuth bool
	}{
		{"relative path", func() string { return "/sapi/x" }, RequestOptions{}, true},
		{"absolute same origin", func() string { return sapiSrv.URL + "/sapi/x" }, RequestOptions{}, true},
		{"skipAuth on same origin", func() string { return "/sapi/x" }, RequestOptions{SkipAuth: true}, false},
		{"cross origin presigned URL", func() string { return s3Srv.URL + "/bucket/key?X-Amz-Signature=abc&partNumber=2" }, RequestOptions{Body: []byte("data")}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			*sapiGot, *s3Got = nil, nil
			c := New("pub", fixedAuth{}, Options{BaseURI: sapiSrv.URL})
			if _, err := c.Do(context.Background(), "PUT", tt.target(), &tt.opts); err != nil {
				t.Fatal(err)
			}
			all := append(append([]seen{}, *sapiGot...), *s3Got...)
			if len(all) != 1 {
				t.Fatalf("%d requests", len(all))
			}
			if has := all[0].header.Get("rpctoken") != ""; has != tt.wantAuth {
				t.Fatalf("rpctoken present = %v, want %v", has, tt.wantAuth)
			}
			if !tt.wantAuth && len(*s3Got) == 1 && (*s3Got)[0].rawQuery != "X-Amz-Signature=abc&partNumber=2" {
				t.Fatalf("presigned query was changed: %q", (*s3Got)[0].rawQuery)
			}
		})
	}
}

func TestAuthHeaderKeepsItsNameOnTheWire(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	raw := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		raw <- string(buf[:n])
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}")
	}()
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://" + ln.Addr().String()})
	if _, err := c.Do(context.Background(), "GET", "/", nil); err != nil {
		t.Fatal(err)
	}
	if got := <-raw; !strings.Contains(got, "\r\nrpctoken: TOKEN-VALUE\r\n") {
		t.Fatalf("request was:\n%s", got)
	}
}

func TestRedirectToOtherOriginIsNotFollowed(t *testing.T) {
	contacted := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted = true }))
	defer other.Close()
	sapi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/elsewhere?sig=SECRETSIG", http.StatusFound)
	}))
	defer sapi.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: sapi.URL})
	r, err := c.Do(context.Background(), "GET", "/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if contacted || r.StatusCode != 302 {
		t.Fatalf("redirect to another origin was followed (contacted=%v, status=%d)", contacted, r.StatusCode)
	}
}

func TestRedirectsOutsideSapiOriginAreNotFollowed(t *testing.T) {
	// A request that starts on another origin (a presigned URL) never follows.
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer target.Close()
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/y", http.StatusTemporaryRedirect)
	}))
	defer storage.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://sapi.invalid"})
	r, err := c.Do(context.Background(), "PUT", storage.URL+"/k", &RequestOptions{Body: []byte("x")})
	if err != nil || hit || r.StatusCode != 307 {
		t.Fatalf("err=%v hit=%v status=%d", err, hit, r.StatusCode)
	}
}

func TestSameOriginRedirectIsFollowedWithoutReferer(t *testing.T) {
	var second seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, "/b", http.StatusFound)
			return
		}
		second = seen{path: r.URL.Path, header: r.Header.Clone()}
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	if _, err := c.Do(context.Background(), "GET", "/a", &RequestOptions{Headers: map[string]string{"Referer": "https://x.example/?sig=SECRETSIG"}}); err != nil {
		t.Fatal(err)
	}
	if second.path != "/b" || second.header.Get("Referer") != "" || second.header.Get("rpctoken") == "" {
		t.Fatalf("%+v", second)
	}
}

func TestHeaderOverrideReplacesAuthInAnyCase(t *testing.T) {
	for _, name := range []string{"rpctoken", "RPCTOKEN", "Rpctoken", "rPcToKeN"} {
		t.Run(name, func(t *testing.T) {
			srv, got := recorder(t, 200, `{}`)
			c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
			if _, err := c.Do(context.Background(), "GET", "/", &RequestOptions{Headers: map[string]string{name: "mine"}}); err != nil {
				t.Fatal(err)
			}
			vals := (*got)[0].header.Values("rpctoken")
			if len(vals) != 1 || vals[0] != "mine" {
				t.Fatalf("rpctoken values = %v", vals)
			}
		})
	}
}

func TestNilContext(t *testing.T) {
	var ctx context.Context
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://x.invalid"})
	if _, err := c.Do(ctx, "GET", "/", nil); !errors.Is(err, ErrNilContext) || errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Do: %v", err)
	}
	if _, err := c.PublicationData(ctx); !errors.Is(err, ErrNilContext) {
		t.Fatalf("PublicationData: %v", err)
	}
	if _, err := c.GetCommonClip(ctx, "1", CommonClipGetOptions{}); !errors.Is(err, ErrNilContext) {
		t.Fatalf("GetCommonClip: %v", err)
	}
	if _, err := c.PutTusPart(ctx, "https://s3.example/k", nil); !errors.Is(err, ErrNilContext) {
		t.Fatalf("PutTusPart: %v", err)
	}
}

func TestPublicationDataDoesNotHoldTheLockAcrossTheRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, `{"a":1,"nested":{"b":2},"list":[{"x":3}],"extra":true}`)
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL, Timeout: -1})

	leader := make(chan error, 1)
	go func() { _, err := c.PublicationData(context.Background()); leader <- err }()
	<-started

	// A second caller with a short deadline must give up on its own.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if _, err := c.PublicationData(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter err = %v", err)
	}
	if time.Since(begin) > 2*time.Second {
		t.Fatal("waiter was blocked by the lock")
	}
	close(release)
	if err := <-leader; err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}

	m1, _ := c.PublicationData(context.Background())
	m1["a"] = "changed"
	m1["nested"].(map[string]any)["b"] = "changed"
	m1["list"].([]any)[0].(map[string]any)["x"] = "changed"
	delete(m1, "extra")
	m2, _ := c.PublicationData(context.Background())
	if m2["a"].(json.Number).String() != "1" || m2["nested"].(map[string]any)["b"].(json.Number).String() != "2" || m2["list"].([]any)[0].(map[string]any)["x"].(json.Number).String() != "3" {
		t.Fatalf("cached map was modified through a returned copy: %v", m2)
	}
}

func TestPublicationDataConcurrentCallersShareOneRequest(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, `{"a":1}`)
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if m, err := c.PublicationData(context.Background()); err != nil || m["a"] == nil {
				t.Errorf("%v %v", m, err)
			}
		}()
	}
	wg.Wait()
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("requests = %d, want 1", n)
	}
}

func TestGoModDirective(t *testing.T) {
	b, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\ngo 1.27.5\n") || strings.Contains(string(b), "toolchain") {
		t.Fatalf("go.mod:\n%s", b)
	}
}

func TestOrigin(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://a.example", "https://a.example:443"},
		{"HTTPS://A.Example:443/x", "https://a.example:443"},
		{"http://a.example/x?y", "http://a.example:80"},
		{"https://a.example:8443", "https://a.example:8443"},
		{"ftp://a.example", ""},
		{"/relative", ""},
		{"::bad", ""},
	}
	for _, tt := range tests {
		if got := origin(tt.in); got != tt.want {
			t.Errorf("origin(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestInvalidTargets(t *testing.T) {
	c := New("pub", fixedAuth{}, Options{BaseURI: "https://pub.example"})
	for _, target := range []string{"https://bad host/x?sig=SECRET", "https://%zz/x?sig=SECRET", "https:///nohost?sig=SECRET"} {
		_, err := c.Do(context.Background(), "GET", target, nil)
		if !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("%q: err = %v", target, err)
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("error carries the URL: %v", err)
		}
	}
}

func TestResponseAccessors(t *testing.T) {
	srv, _ := recorder(t, 201, `{"id":12345678901234567890}`)
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	r, err := c.Do(context.Background(), "PUT", srv.URL+"/bucket/key?partNumber=3&X-Amz-Signature=abc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() || r.Category() != CategorySuccessful || r.StatusCode != 201 || r.Status != "Created" {
		t.Fatalf("%+v", r)
	}
	if r.Header("etag") != `"abc"` {
		t.Fatalf("etag %q", r.Header("etag"))
	}
	if v, ok := r.QueryParam("partNumber"); !ok || v != "3" {
		t.Fatalf("partNumber %q %v", v, ok)
	}
	if _, ok := r.QueryParam("missing"); ok {
		t.Fatal("missing param found")
	}
	if r.Path() != "/bucket/key" {
		t.Fatalf("path %q", r.Path())
	}
	if strings.Contains(r.String(), "abc") || strings.Contains(r.String(), srv.URL) {
		t.Fatal("String leaks the URL")
	}
	obj, err := r.JSONObject()
	if err != nil {
		t.Fatal(err)
	}
	if got := obj["id"].(interface{ String() string }).String(); got != "12345678901234567890" {
		t.Fatalf("large number lost digits: %s", got)
	}
}

func TestAssertOKCategories(t *testing.T) {
	tests := []struct {
		status   int
		wantOK   bool
		wantCat  StatusCategory
		client   bool
		server   bool
		wantText string
	}{
		{200, true, CategorySuccessful, false, false, ""},
		{204, true, CategorySuccessful, false, false, ""},
		{302, false, CategoryRedirection, false, false, "sapi: HTTP 302 Found"},
		{404, false, CategoryClientError, true, false, "sapi: HTTP 404 Not Found"},
		{412, false, CategoryClientError, true, false, "sapi: HTTP 412 Precondition Failed"},
		{500, false, CategoryServerError, false, true, "sapi: HTTP 500 Internal Server Error"},
		{503, false, CategoryServerError, false, true, "sapi: HTTP 503 Service Unavailable"},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			srv, _ := recorder(t, tt.status, `{"error":"details"}`)
			c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL, HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
			r, err := c.Do(context.Background(), "GET", "/x", nil)
			if err != nil {
				t.Fatal(err)
			}
			err = r.AssertOK()
			if tt.wantOK {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var he *HTTPError
			if !errors.As(err, &he) {
				t.Fatalf("err = %v", err)
			}
			if he.StatusCode != tt.status || he.Category != tt.wantCat || he.IsClientError() != tt.client || he.IsServerError() != tt.server || he.Error() != tt.wantText {
				t.Fatalf("%+v %q", he, he.Error())
			}
			if he.Body != `{"error":"details"}` || strings.Contains(he.Error(), "details") {
				t.Fatal("body must be available but not in the text")
			}
		})
	}
}

func TestCategoryOf(t *testing.T) {
	tests := map[int]StatusCategory{99: CategoryUnknown, 100: CategoryInformational, 199: CategoryInformational, 200: CategorySuccessful, 299: CategorySuccessful, 300: CategoryRedirection, 399: CategoryRedirection, 400: CategoryClientError, 499: CategoryClientError, 500: CategoryServerError, 599: CategoryServerError, 600: CategoryUnknown}
	for code, want := range tests {
		if got := CategoryOf(code); got != want {
			t.Errorf("CategoryOf(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestResponseListHelpers(t *testing.T) {
	ok, bad := &Response{StatusCode: 200}, &Response{StatusCode: 500, Status: "Internal Server Error"}
	if !AllOK([]*Response{ok, ok}) || AllOK([]*Response{ok, bad}) {
		t.Fatal("AllOK")
	}
	if err := AssertAllOK([]*Response{ok, ok}); err != nil {
		t.Fatal(err)
	}
	if err := AssertAllOK([]*Response{ok, bad}); err == nil {
		t.Fatal("AssertAllOK passed a 500")
	}
	if f := FailedResponses([]*Response{ok, bad, ok}); len(f) != 1 || f[0] != bad {
		t.Fatal("FailedResponses")
	}
}

func TestEmptyAndInvalidBodies(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantNil bool
		wantErr bool
	}{
		{"empty is nil", "", true, false},
		{"object", `{"a":1}`, false, false},
		{"json null", `null`, true, false},
		{"array is not an object", `[1]`, false, true},
		{"not json", `<html>secret-page</html>`, false, true},
		{"trailing data", `{"a":1} {"b":2}`, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := (&Response{Body: []byte(tt.body)}).JSONObject()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err != nil {
				if !errors.Is(err, ErrInvalidResponse) || strings.Contains(err.Error(), "secret-page") {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if (m == nil) != tt.wantNil {
				t.Fatalf("m = %v", m)
			}
		})
	}
}

func TestBodyTooLarge(t *testing.T) {
	srv, _ := recorder(t, 200, strings.Repeat("x", 100))
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL, MaxBodyBytes: 50})
	if _, err := c.Do(context.Background(), "GET", "/", nil); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestTimeoutAndOverride(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL, Timeout: 20 * time.Millisecond})
	_, err := c.Do(context.Background(), "GET", "/", nil)
	var ce *ConnectionError
	if !errors.As(err, &ce) || !ce.Timeout() || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	// Per-request override.
	_, err = New("pub", fixedAuth{}, Options{BaseURI: srv.URL, Timeout: time.Hour}).Do(context.Background(), "GET", "/", &RequestOptions{Timeout: 20 * time.Millisecond})
	if !errors.As(err, &ce) || !ce.Timeout() {
		t.Fatalf("override err = %v", err)
	}
}

func TestContextCancel(t *testing.T) {
	srv, _ := recorder(t, 200, `{}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New("pub", fixedAuth{}, Options{BaseURI: srv.URL}).Do(ctx, "GET", "/", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPublicationDataCachesSuccessOnly(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(500)
			return
		}
		_, _ = io.WriteString(w, `{"defaultMediaAssetPath":"https://cdn.example"}`)
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	if _, err := c.PublicationData(context.Background()); err == nil {
		t.Fatal("first call should fail")
	}
	for range 2 {
		m, err := c.PublicationData(context.Background())
		if err != nil || m["defaultMediaAssetPath"] != "https://cdn.example" {
			t.Fatalf("%v %v", m, err)
		}
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (one failure, one cached success)", calls)
	}
}

func TestDefaultBaseURIAndNoAuth(t *testing.T) {
	c := New("acme", nil, Options{})
	if c.BaseURI() != "https://acme.bbvms.com" || c.Publication() != "acme" {
		t.Fatalf("%s", c.BaseURI())
	}
	srv, got := recorder(t, 200, `{}`)
	if _, err := New("p", nil, Options{BaseURI: srv.URL}).Do(context.Background(), "GET", "/", nil); err != nil {
		t.Fatal(err)
	}
	if (*got)[0].header.Get("rpctoken") != "" {
		t.Fatal("NoAuth sent a token")
	}
}

func TestNewWithRPCTokenSignsRequests(t *testing.T) {
	srv, got := recorder(t, 200, `{}`)
	c := NewWithRPCToken("pub", 9, "shh", Options{BaseURI: srv.URL})
	if _, err := c.Do(context.Background(), "GET", "/", nil); err != nil {
		t.Fatal(err)
	}
	tok := (*got)[0].header.Get("rpctoken")
	id, hexPart, _ := strings.Cut(tok, "-")
	if id != "9" || len(hexPart) != 40 {
		t.Fatalf("token %q", tok)
	}
}

type panicOnce struct{ done bool }

func (p *panicOnce) Authenticate() map[string]string {
	if !p.done {
		p.done = true
		panic("boom")
	}
	return nil
}

func TestPublicationDataPanicDoesNotStrandWaiters(t *testing.T) {
	srv, _ := recorder(t, 200, `{"a":1}`)
	c := New("pub", &panicOnce{}, Options{BaseURI: srv.URL})
	func() {
		defer func() { _ = recover() }()
		_, _ = c.PublicationData(context.Background())
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := c.PublicationData(ctx)
	if err != nil || m["a"] == nil {
		t.Fatalf("%v %v", m, err)
	}
}

func TestDeepCopy(t *testing.T) {
	in := map[string]any{"a": []any{map[string]any{"b": json.Number("1")}, "s"}, "n": nil}
	out := deepCopy(in)
	out["a"].([]any)[0].(map[string]any)["b"] = "x"
	out["a"].([]any)[1] = "y"
	if in["a"].([]any)[0].(map[string]any)["b"] != json.Number("1") || in["a"].([]any)[1] != "s" {
		t.Fatal("copy shares structure")
	}
	if deepCopy(nil) != nil {
		t.Fatal("nil map")
	}
}

func TestHeaderOverridesWithDifferingCaseAreDeterministic(t *testing.T) {
	// One server (one connection) for all rounds: a server per round used up
	// the ephemeral ports when many test binaries ran in parallel.
	srv, got := recorder(t, 200, `{}`)
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	for i := range 30 {
		if _, err := c.Do(context.Background(), "GET", "/", &RequestOptions{Headers: map[string]string{"x-a": "lower", "X-A": "upper"}}); err != nil {
			t.Fatal(err)
		}
		if len(*got) != i+1 {
			t.Fatalf("%d requests after round %d", len(*got), i)
		}
		if v := (*got)[i].header.Values("X-A"); len(v) != 1 || v[0] != "lower" { // "x-a" sorts after "X-A"
			t.Fatalf("values %v", v)
		}
	}
	m := mergeHeaders(TusHeaders(), map[string]string{"tus-resumable": "2", "TUS-RESUMABLE": "3"})
	if len(m) != 1 || m["tus-resumable"] != "2" {
		t.Fatalf("%v", m)
	}
}
