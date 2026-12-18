package sapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// CommonClipGetOptions are the options of GetCommonClip.
type CommonClipGetOptions struct {
	// IncludeJobs asks SAPI for the clip's jobs (the includejobs parameter,
	// always sent explicitly).
	IncludeJobs bool
	// Lang is the language code of the metadata to read; empty for the default.
	Lang string
	// Fresh adds a unique parameter so that no cache answers the read: for a
	// check right before a write.
	Fresh bool
}

// CommonClipWriteOptions are the options of UpdateCommonClip.
type CommonClipWriteOptions struct {
	SoftSave bool
	Lang     string
}

// ClipInfo is what a clip is: all fields are empty when SAPI did not say.
type ClipInfo struct {
	MediaType string // lower case
	Status    string
	UseType   string
	Title     string
}

func clipPath(id string) (string, error) {
	if id == "" {
		return "", errors.New("sapi: a clip id is required")
	}
	return "/sapi/commonclip/" + escapeComponent(id), nil
}

// GetCommonClip reads a clip through the commonclip route, which also knows
// clips that the mediaclip route answers 404 for (an image uploaded as a
// creative). A non-2xx answer is an *HTTPError.
func (c *Client) GetCommonClip(ctx context.Context, id string, o CommonClipGetOptions) (map[string]any, error) {
	path, err := clipPath(id)
	if err != nil {
		return nil, err
	}
	q := map[string]string{"includejobs": strconv.FormatBool(o.IncludeJobs)}
	if o.Lang != "" {
		q["lang"] = o.Lang
	}
	if o.Fresh {
		q["_"] = freshValue()
	}
	return c.getObject(ctx, path, q)
}

// GetClipInfo reads a clip fresh, without jobs, and returns what it is.
func (c *Client) GetClipInfo(ctx context.Context, id string) (ClipInfo, error) {
	raw, err := c.GetCommonClip(ctx, id, CommonClipGetOptions{Fresh: true})
	if err != nil {
		return ClipInfo{}, err
	}
	return ClipInfoFrom(raw), nil
}

// ClipInfoFrom extracts the ClipInfo of a decoded clip.
func ClipInfoFrom(raw map[string]any) ClipInfo {
	var info ClipInfo
	if s, ok := nonEmptyString(raw["mediatype"]); ok {
		info.MediaType = strings.ToLower(s)
	}
	info.Status, _ = nonEmptyString(raw["status"])
	info.UseType, _ = nonEmptyString(raw["usetype"])
	info.Title, _ = nonEmptyString(raw["title"])
	return info
}

// UpdateCommonClip saves props (any JSON value, normally a map of the changed
// fields) on a clip and returns the decoded answer. A non-2xx answer is an
// *HTTPError.
func (c *Client) UpdateCommonClip(ctx context.Context, id string, props any, o CommonClipWriteOptions) (map[string]any, error) {
	path, err := clipPath(id)
	if err != nil {
		return nil, err
	}
	q := map[string]string{}
	if o.SoftSave {
		q["softsave"] = "true"
	}
	if o.Lang != "" {
		q["lang"] = o.Lang
	}
	return c.sendObject(ctx, http.MethodPut, path, q, props)
}

// PublishCommonClip publishes one clip or creative (status only).
func (c *Client) PublishCommonClip(ctx context.Context, id string) error {
	_, err := c.UpdateCommonClip(ctx, id, map[string]any{"status": "published"}, CommonClipWriteOptions{})
	return err
}

// getObject sends a GET and returns the JSON object of a 2xx answer.
func (c *Client) getObject(ctx context.Context, path string, query map[string]string) (map[string]any, error) {
	return c.sendObject(ctx, http.MethodGet, path, query, nil)
}

func (c *Client) sendObject(ctx context.Context, method, path string, query map[string]string, body any) (map[string]any, error) {
	resp, err := c.Do(ctx, method, path, &RequestOptions{Query: query, JSON: body})
	if err != nil {
		return nil, err
	}
	if err := resp.AssertOK(); err != nil {
		return nil, err
	}
	obj, err := resp.JSONObject()
	if err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, ErrInvalidResponse
	}
	return obj, nil
}
