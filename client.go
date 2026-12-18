package sapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxBodyBytes = 64 << 20
	maxRedirects        = 10
)

// ErrNilContext is returned when a nil context is passed.
var ErrNilContext = errors.New("sapi: nil context")

// ErrInvalidURL is returned for a request target that cannot be parsed. The
// target itself is not part of the error, because it can be a presigned URL.
var ErrInvalidURL = errors.New("sapi: invalid request URL")

// Options configures a Client. The zero value is usable.
type Options struct {
	// BaseURI is the SAPI origin. Default: https://<publication>.bbvms.com
	BaseURI string
	// HTTPClient is used for requests. Default: a client with no timeout of
	// its own (the per-request Timeout applies). Its CheckRedirect is wrapped
	// so that the auth header is never sent to another origin.
	HTTPClient *http.Client
	// Timeout per request, including reading the body. Default 30 s; a
	// negative value disables it.
	Timeout time.Duration
	// MaxBodyBytes caps a response body. Default 64 MiB.
	MaxBodyBytes int64
}

// RequestOptions are the optional parts of one request.
type RequestOptions struct {
	// Query parameters; they are set on the URL (replacing a parameter of the
	// same name) and encoded sorted by key. A URL without Query is sent as given.
	Query map[string]string
	// JSON, when not nil, is the request body, encoded without HTML escaping,
	// with Content-Type application/json. Use json.RawMessage("null") to send null.
	JSON any
	// Body is a raw body, used when JSON is nil. It is sent with a
	// Content-Length.
	Body []byte
	// Headers are extra request headers; they override the auth headers.
	Headers map[string]string
	// SkipAuth suppresses the auth headers even for the SAPI origin. Without
	// it they are attached to the SAPI origin only.
	SkipAuth bool
	// Timeout overrides Options.Timeout; negative disables it.
	Timeout time.Duration
	// NoRedirect returns a 3xx response as it is instead of following it.
	NoRedirect bool
}

// Client talks to one publication's SAPI. It is safe for concurrent use.
type Client struct {
	publication string
	auth        Authenticator
	baseURI     string
	baseOrigin  string
	http        *http.Client
	timeout     time.Duration
	maxBody     int64

	pubMu   sync.Mutex
	pubData map[string]any
	pubWait chan struct{}
}

// New returns a Client for publication using auth.
func New(publication string, auth Authenticator, opts Options) *Client {
	if auth == nil {
		auth = NoAuth{}
	}
	base := opts.BaseURI
	if base == "" {
		base = "https://" + publication + ".bbvms.com"
	}
	c := &Client{publication: publication, auth: auth, baseURI: base, timeout: opts.Timeout, maxBody: opts.MaxBodyBytes}
	c.baseOrigin = origin(base)
	if c.timeout == 0 {
		c.timeout = defaultTimeout
	}
	if c.maxBody <= 0 {
		c.maxBody = defaultMaxBodyBytes
	}
	hc := &http.Client{}
	if opts.HTTPClient != nil {
		cp := *opts.HTTPClient
		hc = &cp
	}
	orig := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// Redirects are followed only inside the SAPI origin: neither a
		// request that started elsewhere (a presigned storage URL) nor one
		// that points elsewhere is followed; the 3xx response is returned.
		if c.baseOrigin == "" || origin(via[0].URL.String()) != c.baseOrigin || origin(req.URL.String()) != c.baseOrigin {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		if orig != nil {
			return orig(req, via)
		}
		if len(via) >= maxRedirects {
			return errRedirect
		}
		return nil
	}
	c.http = hc
	return c
}

// NewWithRPCToken returns a Client that signs requests with an rpctoken.
func NewWithRPCToken(publication string, tokenID int64, sharedSecret string, opts Options) *Client {
	return New(publication, NewRPCTokenAuthenticator(tokenID, sharedSecret), opts)
}

// Publication returns the publication name.
func (c *Client) Publication() string { return c.publication }

// BaseURI returns the SAPI origin that relative paths resolve against.
func (c *Client) BaseURI() string { return c.baseURI }

// resolve builds the request URL and says whether it is the SAPI origin.
func (c *Client) resolve(path string, query map[string]string) (string, bool, error) {
	target := path
	if !hasHTTPPrefix(path) {
		target = c.baseURI + path
	}
	if len(query) > 0 {
		u, err := url.Parse(target)
		if err != nil {
			return "", false, ErrInvalidURL
		}
		q := u.Query()
		for k, v := range query {
			q.Set(k, v)
		}
		u.RawQuery = q.Encode()
		target = u.String()
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false, ErrInvalidURL
	}
	return target, origin(target) == c.baseOrigin && c.baseOrigin != "", nil
}

// Do sends one request. Relative paths resolve against the base URI. A
// non-2xx status is not an error here; see Response.AssertOK. Errors are
// *ConnectionError for transport failures (never with the URL in the text),
// ErrInvalidURL, ErrBodyTooLarge or an encoding error for the JSON body.
func (c *Client) Do(ctx context.Context, method, path string, opts *RequestOptions) (*Response, error) {
	if ctx == nil {
		return nil, ErrNilContext
	}
	if opts == nil {
		opts = &RequestOptions{}
	}
	target, sameOrigin, err := c.resolve(path, opts.Query)
	if err != nil {
		return nil, err
	}

	var body []byte
	contentType := ""
	switch {
	case opts.JSON != nil:
		body, err = EncodeJSON(opts.JSON)
		if err != nil {
			return nil, errors.New("sapi: request body cannot be encoded as JSON")
		}
		contentType = "application/json"
	case opts.Body != nil:
		body = opts.Body
	}

	timeout := c.timeout
	if opts.Timeout != 0 {
		timeout = opts.Timeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, ErrInvalidURL
	}
	if !opts.SkipAuth && sameOrigin {
		for k, v := range c.auth.Authenticate() {
			req.Header[k] = []string{v} // the key is kept as given
		}
	}
	for _, k := range slices.Sorted(maps.Keys(opts.Headers)) {
		setHeader(req.Header, k, opts.Headers[k])
	}
	if contentType != "" {
		setHeader(req.Header, "Content-Type", contentType)
	}

	hc := c.http
	if opts.NoRedirect {
		cp := *hc
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		hc = &cp
	}
	resp, err := hc.Do(req)
	if err != nil {
		// err is a *url.Error whose text holds the URL: it is dropped here.
		return nil, connectionError(err, ctx.Err())
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		ce := connectionError(err, ctx.Err())
		if ce.Kind == "network" {
			ce.Kind = "body"
		}
		return nil, ce
	}
	if int64(len(data)) > c.maxBody {
		return nil, ErrBodyTooLarge
	}
	return &Response{
		Method:     method,
		StatusCode: resp.StatusCode,
		Status:     reasonPhrase(resp.Status, resp.StatusCode),
		Headers:    resp.Header.Clone(),
		Body:       data,
		url:        target,
	}, nil
}

// PublicationData reads /sapi/publication once and caches a successful
// answer; the caller gets its own deep copy (maps and slices), so changing it
// never changes the cache. The lock is not held during the request: concurrent
// callers wait for the one in flight and give up when their own ctx ends.
func (c *Client) PublicationData(ctx context.Context) (map[string]any, error) {
	if ctx == nil {
		return nil, ErrNilContext
	}
	for {
		c.pubMu.Lock()
		if c.pubData != nil {
			m := deepCopy(c.pubData)
			c.pubMu.Unlock()
			return m, nil
		}
		if c.pubWait == nil {
			done := make(chan struct{})
			c.pubWait = done
			c.pubMu.Unlock()
			m, err := c.leadPublication(ctx, done)
			if err != nil {
				return nil, err
			}
			return deepCopy(m), nil
		}
		wait := c.pubWait
		c.pubMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, connectionError(ctx.Err(), ctx.Err())
		}
	}
}

// leadPublication fetches the publication data for every waiter. The cache is
// filled and the waiters are released in a defer, so a panic in the request
// cannot strand them.
func (c *Client) leadPublication(ctx context.Context, done chan struct{}) (m map[string]any, err error) {
	defer func() {
		c.pubMu.Lock()
		if err == nil && m != nil {
			c.pubData = m
		}
		c.pubWait = nil
		c.pubMu.Unlock()
		close(done)
	}()
	return c.fetchPublication(ctx)
}

func (c *Client) fetchPublication(ctx context.Context) (map[string]any, error) {
	resp, err := c.Do(ctx, http.MethodGet, "/sapi/publication", nil)
	if err != nil {
		return nil, err
	}
	if err := resp.AssertOK(); err != nil {
		return nil, err
	}
	m, err := resp.JSONObject()
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrInvalidResponse
	}
	return m, nil
}

func hasHTTPPrefix(s string) bool {
	l := strings.ToLower(s)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// origin returns "scheme://host:port" in lower case with the default port
// made explicit, or "" when s is not an absolute http(s) URL.
func origin(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return ""
		}
	}
	return scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// setHeader sets a header after deleting every existing one of the same name
// in any letter case, so an override replaces the auth header.
func setHeader(h http.Header, k, v string) {
	for existing := range h {
		if strings.EqualFold(existing, k) {
			delete(h, existing)
		}
	}
	h.Set(k, v)
}
