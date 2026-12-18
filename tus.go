package sapi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// TusResumable is the value of the Tus-Resumable header. SAPI refuses (412) a
// call on an upload session that lacks it, so the Client sends it on every
// session call.
const TusResumable = "1.0.0"

// TusResumableHeader is the name of the Tus-Resumable header.
const TusResumableHeader = "Tus-Resumable"

// tusIDPattern is what an upload session id may look like. It goes into a
// URL path, so only plain URL characters are accepted (1 to 255 of
// A-Z a-z 0-9 . _ ~ = + : @ -). ValidTusID is the public check.
var tusIDPattern = regexp.MustCompile(`^[A-Za-z0-9._~=+:@-]{1,255}$`)

// ValidTusID reports whether id is 1 to 255 characters of A-Z a-z 0-9 . _ ~ =
// + : @ - and is not made of dots only ("." and ".." would change the path of
// the call).
func ValidTusID(id string) bool {
	return tusIDPattern.MatchString(id) && strings.Trim(id, ".") != ""
}

// ErrInvalidTusID is returned for a session id that does not satisfy ValidTusID.
var ErrInvalidTusID = errors.New("sapi: invalid upload session id")

// TusHeaders returns a new map with the headers every session call carries.
func TusHeaders() map[string]string {
	return map[string]string{TusResumableHeader: TusResumable}
}

// TusStartParams describes the file about to be uploaded.
type TusStartParams struct {
	ClipID   string
	Filename string
	Filetype string
	Size     int64
}

// TusPartURL is the presigned URL of one part (a PUT of that part's bytes).
type TusPartURL struct {
	PartNumber int
	URL        SignedURL
}

// TusSession is a started upload session.
type TusSession struct {
	UploadID string
	PartSize int64
	URLs     []TusPartURL
}

// TusPart is an uploaded part: its number and the ETag storage returned
// (without quotes; SAPI accepts it that way).
type TusPart struct {
	Part int
	ETag string
}

// TusCompleteResult is the outcome of CompleteTusUpload.
type TusCompleteResult string

// The outcomes of completing an upload.
const (
	TusCompleted  TusCompleteResult = "completed"
	TusPartsWrong TusCompleteResult = "parts_wrong" // HTTP 500: one or more parts are wrong or missing; the session stays open
	TusGone       TusCompleteResult = "gone"        // HTTP 404: finished, aborted or expired
)

// TusAbortResult is the outcome of AbortTusUpload.
type TusAbortResult string

// The outcomes of aborting an upload.
const (
	TusAborted   TusAbortResult = "aborted"
	TusAbortGone TusAbortResult = "gone"
)

const tusPathPrefix = "/sapi/tus"

func (c *Client) tusDo(ctx context.Context, method, path string, opts RequestOptions) (*Response, error) {
	opts.Headers = mergeHeaders(TusHeaders(), opts.Headers)
	return c.Do(ctx, method, path, &opts)
}

// mergeHeaders overlays extra on base. Names are compared case-insensitively
// and extra wins; when extra has two names that differ only in case, the one
// that sorts last wins, so the result never depends on map order.
func mergeHeaders(base, extra map[string]string) map[string]string {
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		for existing := range base {
			if strings.EqualFold(existing, k) {
				delete(base, existing)
			}
		}
		base[k] = extra[k]
	}
	return base
}

// StartTusUpload starts an upload session on a clip and returns the first
// part URLs SAPI gives. A SAPI answer that is not an upload session is an
// error wrapping ErrInvalidResponse (without the answer's content).
func (c *Client) StartTusUpload(ctx context.Context, p TusStartParams) (*TusSession, error) {
	if p.ClipID == "" || p.Filename == "" || p.Size < 0 {
		return nil, errors.New("sapi: StartTusUpload needs a clip id, a filename and a size >= 0")
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	resp, err := c.tusDo(ctx, http.MethodPost, tusPathPrefix, RequestOptions{Headers: map[string]string{
		"Upload-Length":   strconv.FormatInt(p.Size, 10),
		"Upload-Metadata": "filename " + b64(p.Filename) + ",filetype " + b64(p.Filetype) + ",mediaclipId " + b64(p.ClipID),
	}})
	if err != nil {
		return nil, err
	}
	if err := resp.AssertOK(); err != nil {
		return nil, err
	}
	body, err := resp.JSONObject()
	if err != nil {
		return nil, err
	}
	sess, ok := parseTusSession(body)
	if !ok {
		return nil, fmt.Errorf("%w: not an upload session", ErrInvalidResponse)
	}
	return sess, nil
}

func parseTusSession(body map[string]any) (*TusSession, bool) {
	id, _ := body["tusUploadId"].(string)
	s3, _ := body["s3"].(map[string]any)
	if !ValidTusID(id) || s3 == nil {
		return nil, false
	}
	partSize, ok := wholeNumber(s3["partSize"])
	if !ok || partSize < 1 {
		return nil, false
	}
	var urls []TusPartURL
	if raw, isList := s3["presignedUrls"].([]any); isList {
		for _, item := range raw {
			m, isObj := item.(map[string]any)
			if !isObj {
				continue
			}
			n, okN := wholeNumber(m["partNumber"])
			u, okU := parseSignedURL(m["url"])
			if !okN || n < 1 || !okU {
				return nil, false
			}
			urls = append(urls, TusPartURL{PartNumber: int(n), URL: u})
		}
	}
	return &TusSession{UploadID: id, PartSize: partSize, URLs: urls}, true
}

// ErrTooManyOptions is returned by PutTusPart when it gets more than one
// PutTusPartOptions value.
var ErrTooManyOptions = errors.New("sapi: at most one options value is accepted")

// ErrInvalidETag is returned for a part with an unusable ETag or number.
var ErrInvalidETag = errors.New("sapi: part has an unusable ETag or number")

// NormalizeETag strips a weak prefix (W/) and one pair of surrounding quotes
// and reports whether what is left is usable: not empty, at most 128 bytes,
// valid UTF-8, and free of white space, control characters (including DEL and
// U+0085), the quote character and the byte order mark U+FEFF.
func NormalizeETag(raw string) (string, bool) {
	e := strings.TrimSpace(raw)
	e = strings.TrimPrefix(e, "W/")
	if len(e) >= 2 && e[0] == '"' && e[len(e)-1] == '"' {
		e = e[1 : len(e)-1]
	}
	if e == "" || len(e) > 128 || !utf8.ValidString(e) || strings.ContainsFunc(e, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' || r == '\uFEFF' }) {
		return "", false
	}
	return e, true
}

// PutTusPartOptions are the optional settings of PutTusPart.
type PutTusPartOptions struct {
	// Timeout for the whole PUT. Zero uses the client's configured timeout
	// (Options.Timeout, default 30 s); a negative value disables it. The Node
	// SDK disables the timeout for part PUTs because their duration scales
	// with the part size; set a negative value, or a larger one, to do the same.
	Timeout time.Duration
}

// PutTusPart sends one part's bytes to its presigned URL (a PUT straight to
// storage, never carrying the rpctoken, redirects refused) and returns the
// ETag storage answers with, without quotes. A failure says only what kind it
// was: an *HTTPError without body, a *ConnectionError, or an error wrapping
// ErrInvalidResponse when the answer has no usable ETag. At most one options
// value is accepted; more than one returns ErrTooManyOptions.
func (c *Client) PutTusPart(ctx context.Context, url SignedURL, data []byte, opts ...PutTusPartOptions) (string, error) {
	if ctx == nil {
		return "", ErrNilContext
	}
	if url == "" {
		return "", ErrInvalidURL
	}
	if len(opts) > 1 {
		return "", ErrTooManyOptions
	}
	var timeout time.Duration
	if len(opts) > 0 {
		timeout = opts[0].Timeout
	}
	if data == nil {
		data = []byte{}
	}
	resp, err := c.Do(ctx, http.MethodPut, url.Reveal(), &RequestOptions{Body: data, SkipAuth: true, NoRedirect: true, Timeout: timeout})
	if err != nil {
		return "", err
	}
	if !resp.OK() {
		return "", &HTTPError{StatusCode: resp.StatusCode, Status: resp.Status, Category: resp.Category()}
	}
	etag, ok := NormalizeETag(resp.Header("ETag"))
	if !ok {
		return "", fmt.Errorf("%w: no usable ETag", ErrInvalidResponse)
	}
	return etag, nil
}

func checkTusID(id string) error {
	if !ValidTusID(id) {
		return ErrInvalidTusID
	}
	return nil
}

// SignTusPart returns the presigned URL for one part, valid for the rest of
// the session.
func (c *Client) SignTusPart(ctx context.Context, uploadID string, part int) (SignedURL, error) {
	if err := checkTusID(uploadID); err != nil {
		return "", err
	}
	if part < 1 {
		return "", errors.New("sapi: part numbers start at 1")
	}
	resp, err := c.tusDo(ctx, http.MethodGet, tusPathPrefix+"/"+escapeComponent(uploadID)+"/sign/"+strconv.Itoa(part), RequestOptions{})
	if err != nil {
		return "", err
	}
	if err := resp.AssertOK(); err != nil {
		return "", err
	}
	body, err := resp.JSONObject()
	if err != nil {
		return "", err
	}
	u, ok := parseSignedURL(body["url"])
	if !ok {
		return "", fmt.Errorf("%w: no signed URL", ErrInvalidResponse)
	}
	return u, nil
}

// CompleteTusUpload completes the session with the parts' ETags. Statuses
// other than 2xx, 500 and 404 come back as *HTTPError.
func (c *Client) CompleteTusUpload(ctx context.Context, uploadID string, parts []TusPart) (TusCompleteResult, error) {
	if err := checkTusID(uploadID); err != nil {
		return "", err
	}
	type wirePart struct {
		PartNumber int
		ETag       string
	}
	list := make([]wirePart, 0, len(parts))
	for _, p := range parts {
		etag, ok := NormalizeETag(p.ETag)
		if !ok || p.Part < 1 {
			return "", ErrInvalidETag
		}
		list = append(list, wirePart{p.Part, etag})
	}
	resp, err := c.tusDo(ctx, http.MethodPost, tusPathPrefix+"/"+escapeComponent(uploadID)+"/complete", RequestOptions{JSON: struct {
		Parts []wirePart `json:"parts"`
	}{list}})
	if err != nil {
		return "", err
	}
	switch {
	case resp.OK():
		return TusCompleted, nil
	case resp.StatusCode == http.StatusInternalServerError:
		return TusPartsWrong, nil
	case resp.StatusCode == http.StatusNotFound:
		return TusGone, nil
	}
	return "", resp.AssertOK()
}

// AbortTusUpload aborts the session. TusAbortGone means there is none
// (already finished or aborted).
func (c *Client) AbortTusUpload(ctx context.Context, uploadID string) (TusAbortResult, error) {
	if err := checkTusID(uploadID); err != nil {
		return "", err
	}
	resp, err := c.tusDo(ctx, http.MethodDelete, tusPathPrefix+"/"+escapeComponent(uploadID), RequestOptions{})
	if err != nil {
		return "", err
	}
	switch {
	case resp.OK():
		return TusAborted, nil
	case resp.StatusCode == http.StatusNotFound:
		return TusAbortGone, nil
	}
	return "", resp.AssertOK()
}
