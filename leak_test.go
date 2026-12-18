package sapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	secretSig = "X-Amz-Signature=SECRETSIGNATURE"
	secretTok = "TOKEN-VALUE"
)

// everyText renders err in every way a caller might print or log it.
func everyText(err error) string {
	var sb strings.Builder
	for e := err; e != nil; e = errors.Unwrap(e) {
		fmt.Fprintf(&sb, "%v|%+v|%#v|%s|", e, e, e, e.Error())
	}
	return sb.String()
}

func assertNoLeak(t *testing.T, label, text string, extra ...string) {
	t.Helper()
	for _, bad := range append([]string{"SECRETSIGNATURE", secretSig, secretTok, "X-Amz", "127.0.0.1", "localhost", "://"}, extra...) {
		if strings.Contains(text, bad) {
			t.Errorf("%s: error text contains %q: %s", label, bad, text)
		}
	}
}

func TestNoErrorCarriesAPresignedURLOrToken(t *testing.T) {
	// Connection refused is simulated by a transport that fails the dial. A
	// closed httptest port is not stable: another process or test can take
	// it over and then answer the request.
	const closedURL = "http://127.0.0.1:1"
	refuse := &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		},
	}}

	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(hang)

	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again?"+secretSig, http.StatusFound)
	}))
	defer loop.Close()

	tlsSrv := httptest.NewTLSServer(http.NotFoundHandler()) // certificate the default client does not trust
	defer tlsSrv.Close()

	reset := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
	}))
	defer reset.Close()

	trunc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write([]byte("short"))
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
	}))
	defer trunc.Close()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name   string
		base   string
		target string
		ctx    context.Context
		opts   RequestOptions
		hc     *http.Client
	}{
		{"connection refused, relative", closedURL, "/sapi/x?" + secretSig, context.Background(), RequestOptions{Query: map[string]string{"k": "SECRETSIGNATURE"}}, refuse},
		{"connection refused, presigned absolute", closedURL, closedURL + "/bucket/key?" + secretSig, context.Background(), RequestOptions{Body: []byte("x")}, refuse},
		{"timeout", slow.URL, slow.URL + "/p?" + secretSig, context.Background(), RequestOptions{Timeout: 20 * time.Millisecond}, nil},
		{"canceled", slow.URL, slow.URL + "/p?" + secretSig, canceled, RequestOptions{}, nil},
		{"redirect loop", loop.URL, loop.URL + "/p?" + secretSig, context.Background(), RequestOptions{}, nil},
		{"untrusted certificate", tlsSrv.URL, tlsSrv.URL + "/p?" + secretSig, context.Background(), RequestOptions{}, nil},
		{"connection dropped", reset.URL, reset.URL + "/p?" + secretSig, context.Background(), RequestOptions{}, nil},
		{"body cut short", trunc.URL, trunc.URL + "/p?" + secretSig, context.Background(), RequestOptions{}, nil},
		{"dns failure", "http://host.invalid", "http://host.invalid/p?" + secretSig, context.Background(), RequestOptions{}, nil},
		{"unparseable", "http://x.example", "https://bad host/p?" + secretSig, context.Background(), RequestOptions{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New("pub", fixedAuth{}, Options{BaseURI: tt.base, HTTPClient: tt.hc})
			_, err := c.Do(tt.ctx, "PUT", tt.target, &tt.opts)
			if err == nil {
				t.Fatal("expected an error")
			}
			assertNoLeak(t, tt.name, everyText(err))
			var ue interface{ URL() string }
			if errors.As(err, &ue) {
				t.Fatal("error chain exposes a URL")
			}
			// Logging the error through slog must not leak either.
			var buf bytes.Buffer
			slog.New(slog.NewJSONHandler(&buf, nil)).Error("failed", "err", err)
			slog.New(slog.NewTextHandler(&buf, nil)).Error("failed", "err", err)
			assertNoLeak(t, tt.name+" (slog)", buf.String())
		})
	}
}

const s3Denied = `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SignatureDoesNotMatch</Code><Message>The request signature we calculated does not match the signature you provided.</Message><AWSAccessKeyId>AKIAEXAMPLE</AWSAccessKeyId><StringToSign>PUT SECRETSIGNATURE</StringToSign><SignatureProvided>SECRETSIGNATURE</SignatureProvided><RequestId>R1</RequestId></Error>`

// printEveryWay renders v through fmt verbs, JSON and both slog handlers.
func printEveryWay(t *testing.T, v any) string {
	t.Helper()
	var sb strings.Builder
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&sb, verb+"|", v)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	sb.Write(b)
	enc, err := EncodeJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	sb.Write(enc)
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", v)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", v)
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", slog.Any("v", v))
	sb.Write(buf.Bytes())
	return sb.String()
}

func TestHTTPErrorFromPresignedPutHasNoURLOrBody(t *testing.T) {
	srv, _ := recorder(t, 403, s3Denied)
	c := New("pub", fixedAuth{}, Options{BaseURI: "https://sapi.example"})
	r, err := c.Do(context.Background(), "PUT", srv.URL+"/b/k?"+secretSig, &RequestOptions{Body: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	aerr := r.AssertOK()
	var he *HTTPError
	if !errors.As(aerr, &he) || he.Body != s3Denied {
		t.Fatal("the body must stay available in the field")
	}
	assertNoLeak(t, "403", everyText(aerr), srv.URL, "AKIAEXAMPLE", "SignatureProvided", "StringToSign")
	assertNoLeak(t, "403 printed", printEveryWay(t, aerr), srv.URL, "AKIAEXAMPLE", "SignatureProvided", "StringToSign")
	assertNoLeak(t, "403 value", printEveryWay(t, *he), srv.URL, "AKIAEXAMPLE", "SignatureProvided", "StringToSign")
	assertNoLeak(t, "403 pointer", printEveryWay(t, he), srv.URL, "AKIAEXAMPLE", "SignatureProvided", "StringToSign")
}

func TestResponseHasNoURLHeadersOrBodyInAnyForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Secret-Header", "SECRETSIGNATURE")
		w.WriteHeader(403)
		_, _ = io.WriteString(w, s3Denied)
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	r, err := c.Do(context.Background(), "PUT", srv.URL+"/b/k?"+secretSig, &RequestOptions{Body: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]any{"pointer": r, "value": *r} {
		assertNoLeak(t, "response "+name, printEveryWay(t, v), srv.URL, "AKIAEXAMPLE", "SignatureProvided", "StringToSign", "X-Secret-Header", "SignatureDoesNotMatch")
	}
	if r.Header("X-Secret-Header") != "SECRETSIGNATURE" || len(r.Body) == 0 {
		t.Fatal("accessors must still work")
	}
}

func TestTusErrorsAndResultsHaveNoURLOrToken(t *testing.T) {
	signed := "https://s3.example/bucket/key?" + secretSig
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/sapi/tus":
			_, _ = fmt.Fprintf(w, `{"tusUploadId":"u1","s3":{"partSize":5,"presignedUrls":[{"partNumber":1,"url":%q}]}}`, signed)
		default:
			w.WriteHeader(412)
		}
	}))
	defer srv.Close()
	c := New("pub", fixedAuth{}, Options{BaseURI: srv.URL})
	sess, err := c.StartTusUpload(context.Background(), TusStartParams{ClipID: "1", Filename: "a.png", Filetype: "image/png", Size: 3})
	if err != nil {
		t.Fatal(err)
	}
	// Printing the whole session in every way gives no URL.
	for _, s := range []string{fmt.Sprintf("%v", sess), fmt.Sprintf("%+v", sess), fmt.Sprintf("%#v", sess), fmt.Sprintf("%v", *sess), fmt.Sprint(sess.URLs[0].URL), fmt.Sprintf("%q", sess.URLs[0].URL)} {
		assertNoLeak(t, "session", s, "s3.example")
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("session", "s", sess, "u", sess.URLs[0].URL)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("session", "s", sess, "u", sess.URLs[0].URL)
	assertNoLeak(t, "slog session", buf.String(), "s3.example")
	if sess.URLs[0].URL.Reveal() != signed {
		t.Fatal("Reveal must give the URL")
	}
	_, err = c.SignTusPart(context.Background(), "u1", 1)
	assertNoLeak(t, "sign 412", everyText(err))
}

// The SDK never logs: no non-test file imports a logger or writes to the
// process output.
func TestSDKNeverLogs(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	banned := map[string]bool{`"log"`: true, `"log/slog"`: true}
	// logvalue.go only implements slog.LogValuer (redaction); it may import
	// log/slog for slog.Value but must not create or call a logger.
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			if banned[imp.Path.Value] && (f != "logvalue.go" || imp.Path.Value != `"log/slog"`) {
				t.Errorf("%s imports %s", f, imp.Path.Value)
			}
		}
		for _, bad := range []string{"fmt.Print", "os.Stdout", "os.Stderr", "println(", "slog.New", "slog.Default", "slog.Info", "slog.Warn", "slog.Error", "slog.Debug", "slog.Log(", "slog.LogAttrs("} {
			if strings.Contains(string(src), bad) {
				t.Errorf("%s contains %q", f, bad)
			}
		}
	}
}

func TestClassifiedKinds(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"dns", &net.DNSError{Name: "secret.example"}, "dns"},
		{"other", errors.New("boom https://secret.example/x?sig=1"), "network"},
	}
	for _, tt := range tests {
		got := connectionError(tt.err, nil)
		if got.Kind != tt.want || strings.Contains(got.Error(), "secret") {
			t.Errorf("%s: %+v %q", tt.name, got, got.Error())
		}
	}
}
