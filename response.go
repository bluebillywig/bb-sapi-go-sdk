package sapi

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Response is a complete SAPI HTTP response. The request URL is kept private
// (it can be a presigned URL); use Path and QueryParam to inspect it.
type Response struct {
	Method     string
	StatusCode int
	// Status is the reason phrase, e.g. "Not Found".
	Status  string
	Headers http.Header
	Body    []byte

	url string
}

// OK reports a 2xx status.
func (r *Response) OK() bool { return r.Category() == CategorySuccessful }

// Category returns the status code category.
func (r *Response) Category() StatusCategory { return CategoryOf(r.StatusCode) }

// BodyString returns the body as a string.
func (r *Response) BodyString() string { return string(r.Body) }

// AssertOK returns nil for a 2xx response and an *HTTPError otherwise.
func (r *Response) AssertOK() error {
	if r.OK() {
		return nil
	}
	return &HTTPError{StatusCode: r.StatusCode, Status: r.Status, Category: r.Category(), Body: string(r.Body)}
}

// JSON decodes the body into v (see DecodeJSON). An empty body leaves v alone
// and returns nil.
func (r *Response) JSON(v any) error {
	if len(r.Body) == 0 {
		return nil
	}
	return DecodeJSON(r.Body, v)
}

// JSONObject decodes the body as a JSON object. An empty body gives (nil,
// nil); a body that is not an object is an ErrInvalidResponse.
func (r *Response) JSONObject() (map[string]any, error) {
	if len(r.Body) == 0 {
		return nil, nil
	}
	var m map[string]any
	if err := DecodeJSON(r.Body, &m); err != nil {
		return nil, err
	}
	if m == nil { // the JSON value null
		return nil, nil
	}
	return m, nil
}

// Header returns a response header value (case-insensitive), or "".
func (r *Response) Header(name string) string { return r.Headers.Get(name) }

// Path returns the path of the request URL, without host and query.
func (r *Response) Path() string {
	u, err := url.Parse(r.url)
	if err != nil {
		return ""
	}
	return u.Path
}

// QueryParam returns a query parameter of the request URL.
func (r *Response) QueryParam(name string) (string, bool) {
	u, err := url.Parse(r.url)
	if err != nil {
		return "", false
	}
	vals, ok := u.Query()[name]
	if !ok || len(vals) == 0 {
		return "", false
	}
	return vals[0], true
}

// String is a short description without URL, headers or body.
func (r Response) String() string {
	return "sapi.Response{" + r.Method + " " + strconv.Itoa(r.StatusCode) + "}"
}

// GoString is the same as String.
func (r Response) GoString() string { return r.String() }

// Format writes String for every verb, so no verb shows URL, headers or body.
func (r Response) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, r.String()) }

// MarshalJSON gives the method and the status code only.
func (r Response) MarshalJSON() ([]byte, error) {
	return EncodeJSON(struct {
		Method     string `json:"method"`
		StatusCode int    `json:"status_code"`
	}{r.Method, r.StatusCode})
}

// AllOK reports whether every response is 2xx.
func AllOK(rs []*Response) bool {
	for _, r := range rs {
		if !r.OK() {
			return false
		}
	}
	return true
}

// AssertAllOK returns the error of the first response that is not 2xx.
func AssertAllOK(rs []*Response) error {
	for _, r := range rs {
		if err := r.AssertOK(); err != nil {
			return err
		}
	}
	return nil
}

// FailedResponses returns the responses that are not 2xx.
func FailedResponses(rs []*Response) []*Response {
	var out []*Response
	for _, r := range rs {
		if !r.OK() {
			out = append(out, r)
		}
	}
	return out
}

func reasonPhrase(status string, code int) string {
	if p := http.StatusText(code); p != "" {
		return p
	}
	return strings.TrimSpace(strings.TrimPrefix(status, strings.TrimSpace(strings.SplitN(status, " ", 2)[0])))
}
