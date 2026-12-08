package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"llmvet/internal/daemon"
)

// registerRequest is the body of POST /v1/reviews.
type registerRequest struct {
	Protocol      int       `json:"protocol"`
	ClientVersion string    `json:"client_version"`
	HostLabel     string    `json:"host_label"`
	Repo          repoInfo  `json:"repo"`
	Scope         scopeWire `json:"scope"`
	HashLen       int       `json:"hash_len"`
}

type repoInfo struct {
	Name     string `json:"name"`
	Toplevel string `json:"toplevel"`
}

type scopeWire struct {
	Requested string `json:"requested"`
	BaseExpr  string `json:"base_expr"`
	TipExpr   string `json:"tip_expr"`
}

// registerResult is the answer to a registration or an attach.
type registerResult struct {
	ReviewID  string           `json:"review_id"`
	ClientKey string           `json:"client_key"`
	URL       string           `json:"url"`
	Decision  *daemon.Decision `json:"decision"`
	State     string           `json:"state"`
	Review    struct {
		Repo    repoInfo  `json:"repo"`
		Scope   scopeWire `json:"scope"`
		HashLen int       `json:"hash_len"`
	} `json:"review"`
}

func (a *api) register(ctx context.Context, in registerRequest) (*registerResult, error) {
	var out registerResult
	if err := a.request(ctx, http.MethodPost, "/v1/reviews", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *api) attach(ctx context.Context, id string) (*registerResult, error) {
	var out registerResult
	path := "/v1/reviews/" + url.PathEscape(id) + "/attach"
	if err := a.request(ctx, http.MethodPost, path, struct{}{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// pollBody is the body of POST /v1/reviews/{id}/poll.
type pollBody struct {
	Responses []response `json:"responses"`
	Events    []event    `json:"events"`
	Ack       bool       `json:"ack"`
}

type response struct {
	ID     int64             `json:"id"`
	Result json.RawMessage   `json:"result,omitempty"`
	Error  *daemon.WireError `json:"error,omitempty"`
}

type event struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// pollResult is the answer to a poll.
type pollResult struct {
	Requests []requestWire    `json:"requests"`
	Decision *daemon.Decision `json:"decision"`
}

type requestWire struct {
	ID   int64           `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

func (a *api) poll(ctx context.Context, id, key string, in pollBody) (*pollResult, error) {
	var out pollResult
	path := "/v1/reviews/" + url.PathEscape(id) + "/poll"
	if err := a.keyRequest(ctx, key, http.MethodPost, path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (a *api) abort(ctx context.Context, id, key string) error {
	return a.keyRequest(ctx, key, http.MethodDelete, "/v1/reviews/"+url.PathEscape(id), nil, nil)
}

// keyRequest sends a request authorised by a review's client key.
func (a *api) keyRequest(ctx context.Context, key, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return a.do(req, out)
}

// LoginCode asks the daemon for a one-time login code and the UI's URL.
func LoginCode(addr, token string) (code, url string, err error) {
	c, err := httpClient(addr)
	if err != nil {
		return "", "", err
	}
	a := &api{c: c, base: baseOf(addr), token: token}
	var out struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}
	if err := a.request(context.Background(), http.MethodPost, "/v1/login-code", struct{}{}, &out); err != nil {
		return "", "", err
	}
	return out.Code, out.URL, nil
}
