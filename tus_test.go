package sapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func tusServer(t *testing.T, status int, reply string) (*Client, *[]seen) {
	t.Helper()
	srv, got := recorder(t, status, reply)
	return New("pub", fixedAuth{}, Options{BaseURI: srv.URL}), got
}

func TestEverySessionCallCarriesTusResumable(t *testing.T) {
	calls := []struct {
		name string
		do   func(c *Client) error
		meth string
		path string
	}{
		{"start", func(c *Client) error {
			_, err := c.StartTusUpload(context.Background(), TusStartParams{ClipID: "1", Filename: "a", Filetype: "b", Size: 1})
			return err
		}, "POST", "/sapi/tus"},
		{"sign", func(c *Client) error { _, err := c.SignTusPart(context.Background(), "u1", 2); return err }, "GET", "/sapi/tus/u1/sign/2"},
		{"complete", func(c *Client) error {
			_, err := c.CompleteTusUpload(context.Background(), "u1", []TusPart{{1, "e"}})
			return err
		}, "POST", "/sapi/tus/u1/complete"},
		{"abort", func(c *Client) error { _, err := c.AbortTusUpload(context.Background(), "u1"); return err }, "DELETE", "/sapi/tus/u1"},
	}
	for _, tt := range calls {
		t.Run(tt.name, func(t *testing.T) {
			// A 418 makes every call return an error after sending; the request is what we check.
			c, got := tusServer(t, 418, `{}`)
			_ = tt.do(c)
			if len(*got) != 1 {
				t.Fatalf("%d requests", len(*got))
			}
			g := (*got)[0]
			if g.method != tt.meth || g.path != tt.path || g.header.Get("Tus-Resumable") != "1.0.0" {
				t.Fatalf("%+v", g)
			}
		})
	}
}

func TestStartTusUpload(t *testing.T) {
	good := `{"tusUploadId":"abc.DEF-1","s3":{"partSize":"5242880","presignedUrls":[{"partNumber":1,"url":"https://s3.example/k?sig=1"},{"partNumber":"2","url":"https://s3.example/k?sig=2"}]}}`
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string // "" ok, "invalid", "http"
		parts   int
	}{
		{"ok", 200, good, "", 2},
		{"created", 201, good, "", 2},
		{"no urls yet", 200, `{"tusUploadId":"u","s3":{"partSize":10}}`, "", 0},
		{"bad id chars", 200, strings.Replace(good, "abc.DEF-1", "a/b", 1), "invalid", 0},
		{"missing id", 200, `{"s3":{"partSize":10}}`, "invalid", 0},
		{"no s3", 200, `{"tusUploadId":"u"}`, "invalid", 0},
		{"part size zero", 200, `{"tusUploadId":"u","s3":{"partSize":0}}`, "invalid", 0},
		{"part size fraction", 200, `{"tusUploadId":"u","s3":{"partSize":1.5}}`, "invalid", 0},
		{"http url refused", 200, `{"tusUploadId":"u","s3":{"partSize":1,"presignedUrls":[{"partNumber":1,"url":"http://s3.example/k"}]}}`, "invalid", 0},
		{"url with space", 200, `{"tusUploadId":"u","s3":{"partSize":1,"presignedUrls":[{"partNumber":1,"url":"https://s3.example/a b"}]}}`, "invalid", 0},
		{"part number 0", 200, `{"tusUploadId":"u","s3":{"partSize":1,"presignedUrls":[{"partNumber":0,"url":"https://s3.example/k"}]}}`, "invalid", 0},
		{"not json", 200, `oops`, "invalid", 0},
		{"412", 412, `{}`, "http", 0},
		{"500", 500, `{}`, "http", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, got := tusServer(t, tt.status, tt.body)
			sess, err := c.StartTusUpload(context.Background(), TusStartParams{ClipID: "77", Filename: "wïdget.png", Filetype: "image/png", Size: 1234})
			switch tt.wantErr {
			case "":
				if err != nil {
					t.Fatal(err)
				}
				if len(sess.URLs) != tt.parts || sess.UploadID == "" || sess.PartSize < 1 {
					t.Fatalf("%+v", sess)
				}
			case "invalid":
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("err = %v", err)
				}
			case "http":
				var he *HTTPError
				if !errors.As(err, &he) {
					t.Fatalf("err = %v", err)
				}
			}
			h := (*got)[0].header
			if h.Get("Upload-Length") != "1234" {
				t.Fatalf("Upload-Length %q", h.Get("Upload-Length"))
			}
			enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
			want := "filename " + enc("wïdget.png") + ",filetype " + enc("image/png") + ",mediaclipId " + enc("77")
			if h.Get("Upload-Metadata") != want {
				t.Fatalf("Upload-Metadata %q, want %q", h.Get("Upload-Metadata"), want)
			}
		})
	}
	if sess, _ := func() (*TusSession, error) {
		c, _ := tusServer(t, 200, good)
		return c.StartTusUpload(context.Background(), TusStartParams{ClipID: "1", Filename: "f", Size: 0})
	}(); sess == nil || sess.URLs[1].PartNumber != 2 || sess.PartSize != 5242880 {
		t.Fatalf("numeric strings were not read: %+v", sess)
	}
}

func TestStartTusUploadArguments(t *testing.T) {
	c := New("pub", nil, Options{BaseURI: "http://unused.invalid"})
	for _, p := range []TusStartParams{{Filename: "f"}, {ClipID: "1"}, {ClipID: "1", Filename: "f", Size: -1}} {
		if _, err := c.StartTusUpload(context.Background(), p); err == nil {
			t.Errorf("%+v accepted", p)
		}
	}
}

func TestSignTusPart(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		part   int
		status int
		body   string
		want   string
		err    bool
	}{
		{"ok", "u1", 3, 200, `{"url":"https://s3.example/k?sig=9"}`, "https://s3.example/k?sig=9", false},
		{"id is escaped", "a=b+c:d@e", 1, 200, `{"url":"https://s3.example/k"}`, "https://s3.example/k", false},
		{"no url", "u1", 1, 200, `{}`, "", true},
		{"http url", "u1", 1, 200, `{"url":"http://s3.example/k"}`, "", true},
		{"404", "u1", 1, 404, `{}`, "", true},
		{"bad id", "../x", 1, 200, `{}`, "", true},
		{"bad part", "u1", 0, 200, `{}`, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, got := tusServer(t, tt.status, tt.body)
			u, err := c.SignTusPart(context.Background(), tt.id, tt.part)
			if (err != nil) != tt.err {
				t.Fatalf("err = %v", err)
			}
			if err == nil && u.Reveal() != tt.want {
				t.Fatalf("url = %q", u.Reveal())
			}
			if tt.name == "id is escaped" && (*got)[0].path != "/sapi/tus/a=b+c:d@e/sign/1" {
				// The server decodes the escaped path; both forms are the same id.
				t.Fatalf("path %q", (*got)[0].path)
			}
		})
	}
}

func TestCompleteTusUpload(t *testing.T) {
	tests := []struct {
		status  int
		want    TusCompleteResult
		wantErr bool
	}{
		{200, TusCompleted, false},
		{204, TusCompleted, false},
		{500, TusPartsWrong, false},
		{404, TusGone, false},
		{412, "", true},
		{403, "", true},
		{503, "", true},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			c, got := tusServer(t, tt.status, `{}`)
			res, err := c.CompleteTusUpload(context.Background(), "u1", []TusPart{{1, "etag1"}, {2, "etag2"}})
			if (err != nil) != tt.wantErr || res != tt.want {
				t.Fatalf("res=%q err=%v", res, err)
			}
			if b := (*got)[0].body; b != `{"parts":[{"PartNumber":1,"ETag":"etag1"},{"PartNumber":2,"ETag":"etag2"}]}` {
				t.Fatalf("body %s", b)
			}
		})
	}
	if _, err := New("p", nil, Options{BaseURI: "http://x.invalid"}).CompleteTusUpload(context.Background(), "bad id", nil); !errors.Is(err, ErrInvalidTusID) {
		t.Fatalf("err = %v", err)
	}
}

func TestAbortTusUpload(t *testing.T) {
	tests := []struct {
		status  int
		want    TusAbortResult
		wantErr bool
	}{
		{200, TusAborted, false}, {204, TusAborted, false}, {404, TusAbortGone, false}, {500, "", true}, {412, "", true},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			c, _ := tusServer(t, tt.status, ``)
			res, err := c.AbortTusUpload(context.Background(), "u1")
			if (err != nil) != tt.wantErr || res != tt.want {
				t.Fatalf("res=%q err=%v", res, err)
			}
		})
	}
}

func TestValidTusIDPattern(t *testing.T) {
	tests := map[string]bool{
		"abc": true, "a.b": true, ".a": true, "a..": true, "A.b_c~d=e+f:g@h-i": true, strings.Repeat("a", 255): true,
		"": false, strings.Repeat("a", 256): false, "a/b": false, "a b": false, "a?b": false, "a%2fb": false, "ä": false, "a\nb": false, ".": false, "..": false, "...": false,
	}
	for id, want := range tests {
		if got := ValidTusID(id); got != want {
			t.Errorf("%q: %v, want %v", id, got, want)
		}
	}
}

func TestTusHeadersIsACopy(t *testing.T) {
	h := TusHeaders()
	h["Tus-Resumable"] = "changed"
	if TusHeaders()["Tus-Resumable"] != "1.0.0" {
		t.Fatal("shared map")
	}
}

func TestSignedURLRedactsEverywhere(t *testing.T) {
	u := SignedURL("https://s3.example/k?sig=SECRET")
	b, err := EncodeJSON(map[string]any{"u": u})
	if err != nil || strings.Contains(string(b), "SECRET") {
		t.Fatalf("%s %v", b, err)
	}
	if u.Reveal() != "https://s3.example/k?sig=SECRET" {
		t.Fatal("reveal")
	}
}

func TestPresignedPutDoesNotCarryToken(t *testing.T) {
	var gotToken, gotCL string
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("rpctoken")
		gotCL = r.Header.Get("Content-Length")
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("ETag", `"etag-1"`)
	}))
	defer s3.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://sapi.invalid"})
	r, err := c.Do(context.Background(), "PUT", s3.URL+"/k?partNumber=1&sig=x", &RequestOptions{Body: []byte("abcdef"), Timeout: -1})
	if err != nil {
		t.Fatal(err)
	}
	if gotToken != "" || gotCL != "6" || r.Header("ETag") != `"etag-1"` {
		t.Fatalf("token=%q cl=%q etag=%q", gotToken, gotCL, r.Header("ETag"))
	}
}

func TestNormalizeETag(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{`abc`, "abc", true},
		{`"abc"`, "abc", true},
		{`W/"abc"`, "abc", true},
		{`  "abc"  `, "abc", true},
		{`"d41d8cd98f00b204e9800998ecf8427e-2"`, "d41d8cd98f00b204e9800998ecf8427e-2", true},
		{strings.Repeat("a", 128), strings.Repeat("a", 128), true},
		{strings.Repeat("a", 129), "", false},
		{``, "", false},
		{`""`, "", false},
		{`W/`, "", false},
		{`a b`, "", false},
		{"a\tb", "", false},
		{"a\u00a0b", "", false},
		{"a\ufeffb", "", false},
		{`a"b`, "", false},
		{"a\x00b", "", false},
		{"a\x7fb", "", false},
		{"a\xffb", "", false},
		{"a\xc3", "", false},
		{"a\u0085b", "", false},
		{`"a"b"`, "", false},
		{`"abc`, "", false},
	}
	for _, tt := range tests {
		got, ok := NormalizeETag(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("NormalizeETag(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestCompleteTusUploadNormalisesAndValidatesETags(t *testing.T) {
	c, got := tusServer(t, 200, `{}`)
	if _, err := c.CompleteTusUpload(context.Background(), "u1", []TusPart{{1, `W/"aa"`}, {2, `"bb"`}}); err != nil {
		t.Fatal(err)
	}
	if b := (*got)[0].body; b != `{"parts":[{"PartNumber":1,"ETag":"aa"},{"PartNumber":2,"ETag":"bb"}]}` {
		t.Fatalf("body %s", b)
	}
	for _, bad := range []TusPart{{1, ""}, {1, "a b"}, {1, `a"b`}, {1, strings.Repeat("x", 129)}, {0, "ok"}} {
		before := len(*got)
		if _, err := c.CompleteTusUpload(context.Background(), "u1", []TusPart{bad}); !errors.Is(err, ErrInvalidETag) {
			t.Errorf("%+v: err = %v", bad, err)
		}
		if len(*got) != before {
			t.Errorf("%+v: a request was sent", bad)
		}
	}
}

func TestPutTusPart(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		etag    string
		body    string
		want    string
		wantErr string // "", "http", "invalid"
	}{
		{"quoted etag", 200, `"abc123"`, ``, "abc123", ""},
		{"weak etag", 200, `W/"abc123"`, ``, "abc123", ""},
		{"bare etag", 200, `abc123`, ``, "abc123", ""},
		{"missing etag", 200, ``, ``, "", "invalid"},
		{"etag with space", 200, `"a b"`, ``, "", "invalid"},
		{"etag too long", 200, `"` + strings.Repeat("a", 129) + `"`, ``, "", "invalid"},
		{"denied", 403, ``, s3Denied, "", "http"},
		{"server error", 500, `"abc"`, ``, "", "http"},
		{"redirect is not followed", 307, ``, ``, "", "http"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got seen
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got = seen{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Clone(), r.ContentLength}
				if tt.etag != "" {
					w.Header().Set("ETag", tt.etag)
				}
				if tt.status == 307 {
					w.Header().Set("Location", "/elsewhere?sig=SECRETSIGNATURE")
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			// The SAPI origin is the same server here: the token must still not go to a part PUT.
			c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
			u := SignedURL(srv.URL + "/k?partNumber=1&" + secretSig)
			etag, err := c.PutTusPart(context.Background(), u, []byte("part-bytes"))
			switch tt.wantErr {
			case "":
				if err != nil || etag != tt.want {
					t.Fatalf("%q %v", etag, err)
				}
			case "http":
				var he *HTTPError
				if !errors.As(err, &he) || he.Body != "" {
					t.Fatalf("err = %v", err)
				}
			case "invalid":
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("err = %v", err)
				}
			}
			if err != nil {
				assertNoLeak(t, tt.name, everyText(err), srv.URL, "SignatureProvided", "AKIAEXAMPLE")
			}
			if got.method != "PUT" || got.body != "part-bytes" || got.contentLength != 10 || got.header.Get("rpctoken") != "" || got.path != "/k" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestPutTusPartDoesNotFollowRedirect(t *testing.T) {
	hit := false
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer next.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, next.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	// Even when the part URL is on the SAPI origin and so is allowed to redirect elsewhere in general.
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	if _, err := c.PutTusPart(context.Background(), SignedURL(srv.URL+"/k"), []byte("x")); err == nil || hit {
		t.Fatalf("err=%v hit=%v", err, hit)
	}
}

func TestWholeNumber(t *testing.T) {
	tests := []struct {
		in   any
		want int64
		ok   bool
	}{
		{json.Number("5242880"), 5242880, true},
		{json.Number("5242880.0"), 5242880, true},
		{json.Number("5e6"), 5000000, true},
		{json.Number("5E6"), 5000000, true},
		{json.Number("1.5"), 0, false},
		{json.Number("9007199254740992"), 9007199254740992, true},
		{json.Number("9.1e15"), 0, false},
		{json.Number("1e400"), 0, false},
		{json.Number("0x10"), 0, false},
		{json.Number("0x1p4"), 0, false},
		{json.Number("1_000"), 0, false},
		{json.Number("inf"), 0, false},
		{json.Number("NaN"), 0, false},
		{json.Number("+5"), 0, false},
		{json.Number("-5"), -5, true},
		{json.Number("1.5e1"), 15, true},
		{json.Number("9007199254740994.0"), 0, false},
		{json.Number("9007199254740993"), 9007199254740993, true}, // digits only: exact, as documented
		{json.Number("9223372036854775808"), 0, false},            // beyond int64, and beyond 2^53 as a float
		{"0x10", 0, false},
		{"0x1p4", 0, false},
		{"Inf", 0, false},
		{json.Number("abc"), 0, false},
		{5242880.0, 5242880, true},
		{1.5, 0, false},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
		{1e300, 0, false},
		{" 7 ", 7, true},
		{"7.0", 7, true},
		{"5e6", 5000000, true},
		{"7.5", 0, false},
		{"", 0, false},
		{true, 0, false},
		{nil, 0, false},
	}
	for _, tt := range tests {
		got, ok := wholeNumber(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("wholeNumber(%#v) = %d, %v; want %d, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestParseSignedURL(t *testing.T) {
	https := "https://s3.example/"
	tests := []struct {
		name string
		in   any
		ok   bool
	}{
		{"plain", https + "k?sig=1", true},
		{"not a string", 5, false},
		{"http", "http://s3.example/k", false},
		{"scheme only", "https://", false},
		{"space", https + "a b", false},
		{"tab", https + "a\tb", false},
		{"newline", https + "a\nb", false},
		{"no-break space", https + "a\u00a0b", false},
		{"em space", https + "a\u2003b", false},
		{"next line U+0085", https + "a\u0085b", false},
		{"line separator", https + "a\u2028b", false},
		{"BOM", https + "a\ufeffb", false},
		{"trailing BOM", https + "k\ufeff", false},
		{"control", https + "a\x01b", false},
		{"backslash", https + "a\\b", false},
		{"invalid utf-8", https + "a\xffb", false},
		{"4000 units ascii", https + strings.Repeat("a", 4000-len(https)), true},
		{"4001 units ascii", https + strings.Repeat("a", 4001-len(https)), false},
		{"BMP chars count as one unit each", https + strings.Repeat("\u00e9", 4000-len(https)), true},
		{"astral chars count as two units", https + strings.Repeat("\U0001F600", (4000-len(https))/2), true},
		{"astral chars over the limit", https + strings.Repeat("\U0001F600", (4000-len(https))/2+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := parseSignedURL(tt.in); ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
		})
	}
}

func TestDotOnlyTusIDsAreRefusedEverywhere(t *testing.T) {
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://unused.invalid"})
	for _, id := range []string{".", "..", "...", "...."} {
		if ValidTusID(id) {
			t.Errorf("%q valid", id)
		}
		if _, err := c.SignTusPart(context.Background(), id, 1); !errors.Is(err, ErrInvalidTusID) {
			t.Errorf("sign %q: %v", id, err)
		}
		if _, err := c.CompleteTusUpload(context.Background(), id, nil); !errors.Is(err, ErrInvalidTusID) {
			t.Errorf("complete %q: %v", id, err)
		}
		if _, err := c.AbortTusUpload(context.Background(), id); !errors.Is(err, ErrInvalidTusID) {
			t.Errorf("abort %q: %v", id, err)
		}
	}
	// A session answer carrying such an id is refused too.
	cc, _ := tusServer(t, 200, `{"tusUploadId":"..","s3":{"partSize":1}}`)
	if _, err := cc.StartTusUpload(context.Background(), TusStartParams{ClipID: "1", Filename: "f"}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("start: %v", err)
	}
}

func TestPutTusPartTimeoutAndEmptyURL(t *testing.T) {
	if _, err := New("p", nil, Options{BaseURI: "http://x.invalid"}).PutTusPart(context.Background(), "", []byte("x")); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("empty URL: %v", err)
	}
	if _, err := New("p", nil, Options{BaseURI: "http://x.invalid"}).PutTusPart(context.Background(), "http://x.invalid/k", []byte("x"), PutTusPartOptions{}, PutTusPartOptions{}); !errors.Is(err, ErrTooManyOptions) {
		t.Fatalf("two options: %v", err)
	}
	// The handler answers only when the test opens the gate (or the request
	// is cancelled), and says when a request has arrived (only the held call is
	// waited for). No sleeps for ordering.
	gate := make(chan struct{})
	arrived := make(chan struct{}, 8)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-gate:
			w.Header().Set("ETag", `"late"`)
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	var once sync.Once
	open := func() { once.Do(func() { close(gate) }) }
	defer open()
	url := SignedURL(slow.URL + "/k")
	c := New("pub", fixedAuth{}, Options{BaseURI: "http://sapi.invalid", Timeout: 30 * time.Millisecond})

	// Override: a negative value disables the timeout. Start such a call, wait
	// until the server holds it, then let a default-timeout call (the client's
	// configured timeout) expire against the same gate: by then the first call
	// has outlived that timeout. Only then open the gate; it must succeed.
	type result struct {
		etag string
		err  error
	}
	disabled := make(chan result, 1)
	go func() {
		etag, err := c.PutTusPart(context.Background(), url, []byte("x"), PutTusPartOptions{Timeout: -1})
		disabled <- result{etag, err}
	}()
	<-arrived
	if _, err := c.PutTusPart(context.Background(), url, []byte("x")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("configured timeout not used: %v", err)
	}
	// Override: a short one on a client with a long timeout. The calls that
	// time out may expire before they reach the handler, so nothing waits for
	// their arrival.
	c2 := New("pub", fixedAuth{}, Options{BaseURI: "http://sapi.invalid", Timeout: time.Hour})
	if _, err := c2.PutTusPart(context.Background(), url, []byte("x"), PutTusPartOptions{Timeout: 50 * time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("override: %v", err)
	}
	open()
	if r := <-disabled; r.err != nil || r.etag != "late" {
		t.Fatalf("%q %v", r.etag, r.err)
	}
}
