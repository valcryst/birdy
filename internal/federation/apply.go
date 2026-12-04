package federation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The apply half of the protocol. A central Birdy reads what a target allows,
// asks for the target's own redacted preview, and then sends the apply command
// with the hash it previewed. The target renders, checks and writes its own
// config: no config bytes travel in either direction.

// maxPreviewBytes is 4 MiB because a preview is a diff of the whole logical
// config, and a rewritten policy section can quote most of it on both sides.
const maxPreviewBytes = 4 << 20

// maxCapabilitiesBytes covers five short fields; maxApplyAnswerBytes a message
// and an id. A target that answers more is not answering this protocol.
const (
	maxCapabilitiesBytes = 64 << 10
	maxApplyAnswerBytes  = 64 << 10
)

// ErrWriteNotOffered means the target answered a write path with a redirect or
// a 404: it predates the apply API, or an older target's login page intercepted
// the request. The caller must not retry it through another path.
var ErrWriteNotOffered = errors.New("the remote Birdy does not accept remote applies (it may run an older Birdy)")

// errApplyAnswerUnreadable keeps the decoder's message out of the operator's
// flash, which would quote the target's bytes.
var errApplyAnswerUnreadable = errors.New("the target's apply answer could not be read")

// ApplyCommand is what a central Birdy sends to apply the target's candidate:
// the reload style, whether the operator acknowledged the findings, and the hash
// of the candidate the preview showed. A command without a hash is refused by
// the target.
type ApplyCommand struct {
	Soft         bool   `json:"soft"`
	AckRisks     bool   `json:"ackRisks"`
	ExpectedHash string `json:"expectedHash"`
}

// ApplyReference names the pending apply a confirm or rollback acts on, so a
// command can never land on an apply the operator did not see.
type ApplyReference struct {
	PendingID int64 `json:"pendingId"`
}

// ApplyOutcome is a target's answer to a command: the apply it holds armed, or
// the sentence an operator reads after a confirm or rollback. Message never
// carries config text or a secret; the target masks it before answering.
type ApplyOutcome struct {
	PendingID   int64  `json:"pendingId,omitempty"`
	PendingSecs int    `json:"pendingSecs,omitempty"`
	Message     string `json:"message"`
}

// RemoteRefusal is a target's own refusal: the status it answered with and the
// reason it gave. It never quotes the target's URL or an answer the target did
// not shape as this protocol's error object.
type RemoteRefusal struct {
	Status  int
	Message string
}

func (e *RemoteRefusal) Error() string { return e.Message }

// FetchCapabilities reads GET /api/capabilities: the target's build, its BIRD
// dialect, whether it refuses writes, its config mode and the apply it holds
// armed. An older target answers with something other than this read, which is
// ErrNotOffered: it is then observed, never written to.
func (c Client) FetchCapabilities(ctx context.Context) ([]byte, error) {
	return c.getJSON(ctx, "/api/capabilities", maxCapabilitiesBytes, "capabilities")
}

// FetchPreview reads GET /api/changes/preview: the redacted diff, findings and
// the candidate hash, never the candidate text.
func (c Client) FetchPreview(ctx context.Context) ([]byte, error) {
	return c.getJSON(ctx, "/api/changes/preview", maxPreviewBytes, "change preview")
}

// Apply sends the command with the previewed hash. On success the target holds
// the config armed and names it; the caller can then confirm or roll back.
func (c Client) Apply(ctx context.Context, command ApplyCommand) (ApplyOutcome, error) {
	outcome, err := c.postApply(ctx, "/api/apply", command)
	if err != nil {
		return ApplyOutcome{}, err
	}
	if outcome.PendingID <= 0 {
		return ApplyOutcome{}, errApplyAnswerUnreadable
	}
	return outcome, nil
}

// ConfirmApply tells the target to keep the pending apply it holds armed.
func (c Client) ConfirmApply(ctx context.Context, pendingID int64) (ApplyOutcome, error) {
	return c.postApply(ctx, "/api/apply/confirm", ApplyReference{PendingID: pendingID})
}

// RollbackApply tells the target to drop the armed config and record the apply
// as reverted.
func (c Client) RollbackApply(ctx context.Context, pendingID int64) (ApplyOutcome, error) {
	return c.postApply(ctx, "/api/apply/rollback", ApplyReference{PendingID: pendingID})
}

// postApply is the one request shape the write endpoints share: the same token
// as every read, a JSON command, and no header a browser would add (the
// target's host check exempts these exact paths for machine clients only).
func (c Client) postApply(ctx context.Context, path string, payload any) (ApplyOutcome, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" || c.Token == "" {
		return ApplyOutcome{}, errRemoteTargetUnusable
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return ApplyOutcome{}, fmt.Errorf("encode the remote command: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return ApplyOutcome{}, errRemoteRequestUnusable
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "birdy-federation")
	resp, err := c.httpClient(true).Do(req)
	if err != nil {
		return ApplyOutcome{}, describeTransportError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode >= 300 && resp.StatusCode < 400:
		return ApplyOutcome{}, ErrWriteNotOffered
	case resp.StatusCode != http.StatusOK:
		return ApplyOutcome{}, readRefusal(resp)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return ApplyOutcome{}, ErrWriteNotOffered
	}
	var outcome ApplyOutcome
	decoder := json.NewDecoder(io.LimitReader(resp.Body, maxApplyAnswerBytes))
	if err := decoder.Decode(&outcome); err != nil {
		return ApplyOutcome{}, errApplyAnswerUnreadable
	}
	return outcome, nil
}

// readRefusal takes the reason out of the target's {"error": ...} answer. A body
// in any other shape is not quoted: only the status reaches the operator, so a
// proxy's page or an older target's HTML never becomes a flash message.
func readRefusal(resp *http.Response) error {
	body, overLimit, err := readRemoteAnswer(resp.Body, 8<<10)
	if err != nil || overLimit {
		return fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &payload) != nil || strings.TrimSpace(payload.Error) == "" {
		return fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	return &RemoteRefusal{Status: resp.StatusCode, Message: payload.Error}
}
