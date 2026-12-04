package federation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const maxModelPeerBytes = 64 << 10

var (
	// errModelPeerAnswerUnreadable keeps a decoder's message, which quotes the
	// target's bytes, out of the operator's page and flash.
	errModelPeerAnswerUnreadable = errors.New("the target's peer answer could not be read")
	errRemoteTokenRejected       = errors.New("the remote Birdy rejected the instance token (HTTP 401)")
)

// ModelPeer is one peer as an adaptive target reads it: the neighbor the files
// give the peer, and whether the target would accept a change right now. A peer
// that inherits its address states none, and one whose pending draft was written
// against other files is not editable either.
type ModelPeer struct {
	Name     string `json:"name"`
	Neighbor string `json:"neighbor"`
	Editable bool   `json:"editable"`
}

// ModelPeerChange is the whole write side: one address. The target refuses a body
// with any other field, so a password or a template cannot ride along.
type ModelPeerChange struct {
	Neighbor string `json:"neighbor"`
}

// ModelPeerSaved is the target's answer to a stored change: the peer and the
// draft revision that now stages the address.
type ModelPeerSaved struct {
	Name     string `json:"name"`
	Neighbor string `json:"neighbor"`
	Revision int64  `json:"revision"`
}

// FetchModelPeer reads GET /api/model/peers/{name}. ErrNotOffered means the
// target predates the contract; a peer its files do not declare, or declare
// twice, comes back as the target's own RemoteRefusal naming that state.
func (c Client) FetchModelPeer(ctx context.Context, name string) (ModelPeer, error) {
	if name == "" {
		return ModelPeer{}, fmt.Errorf("missing peer name")
	}
	resp, err := c.remoteGet(ctx, modelPeerPath(name), "birdy-federation")
	if err != nil {
		return ModelPeer{}, err
	}
	defer resp.Body.Close()
	return readModelPeerAnswer(resp, name)
}

// SaveModelPeer sends one neighbor change. On success the target holds the change
// as its pending draft and names the revision; its config files stay untouched
// until an apply there runs.
func (c Client) SaveModelPeer(ctx context.Context, name, neighbor string) (ModelPeerSaved, error) {
	if name == "" || strings.TrimSpace(neighbor) == "" {
		return ModelPeerSaved{}, errors.New("a peer change needs a peer name and one neighbor address")
	}
	req, err := c.modelPeerChangeRequest(ctx, name, neighbor)
	if err != nil {
		return ModelPeerSaved{}, err
	}
	resp, err := c.httpClient(true).Do(req)
	if err != nil {
		return ModelPeerSaved{}, describeTransportError(err)
	}
	defer resp.Body.Close()
	return readModelPeerSaved(resp, name)
}

// modelPeerPath is one peer on the target. Escaped, because the name comes from
// the target's config and a slash in it would address another route.
func modelPeerPath(name string) string {
	return "/api/model/peers/" + url.PathEscape(name)
}

// modelPeerChangeRequest builds the write shape the target's host check exempts:
// the bearer token, a JSON body and no header a browser would add.
func (c Client) modelPeerChangeRequest(ctx context.Context, name, neighbor string) (*http.Request, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" || c.Token == "" {
		return nil, errRemoteTargetUnusable
	}
	body, err := json.Marshal(ModelPeerChange{Neighbor: neighbor})
	if err != nil {
		return nil, fmt.Errorf("encode the remote peer change: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+modelPeerPath(name), bytes.NewReader(body))
	if err != nil {
		return nil, errRemoteRequestUnusable
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "birdy-federation")
	return req, nil
}

func readModelPeerAnswer(resp *http.Response, name string) (ModelPeer, error) {
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ModelPeer{}, errRemoteTokenRejected
	case resp.StatusCode != http.StatusOK:
		return ModelPeer{}, modelPeerRefusal(resp, ErrNotOffered)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return ModelPeer{}, ErrNotOffered
	}
	var peer ModelPeer
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelPeerBytes)).Decode(&peer); err != nil {
		return ModelPeer{}, errModelPeerAnswerUnreadable
	}
	if peer.Name != name {
		return ModelPeer{}, errModelPeerAnswerUnreadable
	}
	return peer, nil
}

// readModelPeerSaved answers one stored change. The name has to come back
// unchanged and the revision has to be real: a target that answered for another
// peer or without a draft stored nothing this panel may report.
func readModelPeerSaved(resp *http.Response, name string) (ModelPeerSaved, error) {
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ModelPeerSaved{}, errRemoteTokenRejected
	case resp.StatusCode != http.StatusOK:
		return ModelPeerSaved{}, modelPeerRefusal(resp, ErrWriteNotOffered)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return ModelPeerSaved{}, ErrWriteNotOffered
	}
	var saved ModelPeerSaved
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelPeerBytes)).Decode(&saved); err != nil {
		return ModelPeerSaved{}, errModelPeerAnswerUnreadable
	}
	if saved.Name != name || saved.Revision <= 0 {
		return ModelPeerSaved{}, errModelPeerAnswerUnreadable
	}
	return saved, nil
}

// modelPeerRefusal takes the target's own sentence out of a non-200 answer. A
// body in any other shape is not quoted; a redirect or a bare 404 is what an
// older target answers, so it becomes notOffered rather than a status the
// operator cannot act on.
func modelPeerRefusal(resp *http.Response, notOffered error) error {
	err := readRefusal(resp)
	var refusal *RemoteRefusal
	if errors.As(err, &refusal) {
		return err
	}
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 300 && resp.StatusCode < 400) {
		return notOffered
	}
	return err
}
