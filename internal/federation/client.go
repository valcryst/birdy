// Package federation carries the deliberately small protocol one Birdy panel
// uses towards another Birdy instance: the read-only observation of its live
// state, and the apply commands a central panel sends to its own routers. The
// target renders, checks and writes its own config; no config bytes travel.
package federation

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const maxDashboardBytes = 1 << 20

// defaultHTTPClient is what every remote read goes through unless a caller
// supplies its own client: bounded, never following a redirect, and refusing at
// connect time any address BlockedAddr names.
var defaultHTTPClient = newHTTPClient(BlockedAddr, 5*time.Second)

// writeHTTPClient is the same guarded client without a whole-request deadline.
// A write makes the target render and check a config and arm BIRD's own safety
// timeout, which takes as long as BIRD's parse does. Every write call carries a
// context deadline instead; a fixed ceiling here would abort an apply the
// target is still completing.
var writeHTTPClient = newHTTPClient(BlockedAddr, 0)

// BlockedAddr reports whether an address can only be an SSRF pivot rather than
// a reachable remote Birdy: loopback, link-local (including the cloud metadata
// range 169.254/16 and fe80::/10), unspecified, or multicast — in their
// IPv4-mapped IPv6 forms too. Private and ULA ranges are allowed on purpose:
// routers commonly observe each other over management networks.
//
// It is the single predicate behind both checks birdy makes: the web layer
// applies it to the URL an operator saves, for a friendly error, and the
// transport applies it to the address each connection is actually made to.
func BlockedAddr(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	return addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast()
}

// errBlockedAddr is what a refused connection attempt fails with. It reaches
// the operator in the instance's "last error", so it says what happened in the
// same words as the save-time check.
var errBlockedAddr = errors.New("that address cannot be a remote Birdy target")

// newHTTPClient builds the federation client around a dial-time address check.
//
// Checking the URL when an instance is saved is not enough on its own. A name
// can resolve to a public address that day and to 127.0.0.1 or 169.254.169.254
// the next (or between the check and the request — DNS rebinding), and a name
// that did not resolve at all when it was saved was let through. So the check
// that counts runs in the dialer's Control hook, which the kernel-bound socket
// passes through after name resolution and before connect: the address it sees
// is the literal IP this connection is going to, for every attempt, including
// each address of a multi-record name. The transport sets no proxy, so that
// address is always the remote itself.
//
// blocked is BlockedAddr in production. It is a parameter only so tests, whose
// httptest servers listen on loopback, can build the same client with that one
// range let through. timeout bounds the whole request and the wait for response
// headers; zero leaves both to the caller's context.
func newHTTPClient(blocked func(netip.Addr) bool, timeout time.Duration) *http.Client {
	// Otherwise a zero Dialer, which is what the transport used before it had
	// a DialContext: the client's own timeouts bound the attempt.
	dialer := &net.Dialer{
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				// Not a literal IP and port: nothing birdy dials looks like that,
				// so refuse rather than connect to something unchecked.
				return fmt.Errorf("refusing to connect to %q: %w", address, errBlockedAddr)
			}
			if blocked(ap.Addr()) {
				return errBlockedAddr
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			MaxIdleConns:          16,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   3 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// httpClient picks the read or write client unless a test supplied its own.
func (c Client) httpClient(write bool) *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	if write {
		return writeHTTPClient
	}
	return defaultHTTPClient
}

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

type Event struct {
	ID       int64     `json:"id"`
	Ts       time.Time `json:"ts"`
	Kind     string    `json:"kind"`
	Protocol string    `json:"protocol"`
	Actor    string    `json:"actor,omitempty"`
	Message  string    `json:"message"`
}

// Read errors reach a rendered page, the relayed JSON and an instance's stored
// health, so none may quote the URL, address or answer bytes the raw error carries.
var (
	errRemoteTargetUnusable   = errors.New("remote Birdy target is missing its URL or token")
	errRemoteRequestUnusable  = errors.New("the URL saved for the target cannot be used for a request")
	errRemoteAnswerUnreadable = errors.New("the target's answer could not be read to the end")
	errRemoteEventsUnreadable = errors.New("the target's timeline is not readable JSON")
)

// remoteGet is the one request shape the target's host check exempts; a cookie or
// Fetch Metadata header would lose that exemption and be refused there.
func (c Client) remoteGet(ctx context.Context, pathAndQuery, userAgent string) (*http.Response, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" || c.Token == "" {
		return nil, errRemoteTargetUnusable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+pathAndQuery, nil)
	if err != nil {
		return nil, errRemoteRequestUnusable
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.httpClient(false).Do(req)
	if err != nil {
		return nil, describeTransportError(err)
	}
	return resp, nil
}

func readRemoteAnswer(body io.Reader, maxBytes int64) (data []byte, overLimit bool, err error) {
	data, err = io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, false, errRemoteAnswerUnreadable
	}
	return data, int64(len(data)) > maxBytes, nil
}

// Check performs the same bounded read as FetchDashboard but reports latency
// separately, which lets the fleet UI distinguish a slow target from a down
// target without parsing dashboard details twice.
func (c Client) Check(ctx context.Context) (time.Duration, error) {
	started := time.Now()
	resp, err := c.remoteGet(ctx, "/api/dashboard", "birdy-federation-health")
	if err != nil {
		return time.Since(started), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return time.Since(started), fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10)); err != nil {
		return time.Since(started), errRemoteAnswerUnreadable
	}
	return time.Since(started), nil
}

func (c Client) FetchDashboard(ctx context.Context) ([]byte, error) {
	resp, err := c.remoteGet(ctx, "/api/dashboard", "birdy-federation")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	body, overLimit, err := readRemoteAnswer(resp.Body, maxDashboardBytes)
	if err != nil {
		return nil, err
	}
	if overLimit {
		return nil, fmt.Errorf("remote dashboard exceeds 1 MiB")
	}
	return body, nil
}

// FetchEvents reads only the small, read-only timeline projection used by the
// fleet activity view. The server remains responsible for the result limit.
func (c Client) FetchEvents(ctx context.Context, limit int) ([]Event, error) {
	if limit < 1 || limit > 50 {
		return nil, fmt.Errorf("remote event limit must be between 1 and 50")
	}
	resp, err := c.remoteGet(ctx, fmt.Sprintf("/api/events?limit=%d", limit), "birdy-federation")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Events []Event `json:"events"`
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 256<<10))
	if err := decoder.Decode(&payload); err != nil {
		return nil, errRemoteEventsUnreadable
	}
	return payload.Events, nil
}

// Remote peer reads stay as small as the dashboard: one session's live detail
// and one page of its routes (the target caps a page at 500 summary routes).
const (
	maxPeerDetailBytes = 1 << 20
	maxPeerRoutesBytes = 2 << 20
)

// ErrNotOffered means the target answered, but not with the requested read:
// an older Birdy keeps these paths behind its own login and redirects, or does
// not know them at all. The caller says so instead of showing anything else.
var ErrNotOffered = errors.New("the remote Birdy does not offer this read-only view (it may run an older Birdy)")

// FetchPeerDetail reads GET /api/peers/{name} from the target: the live BIRD
// state of one session, as the target's own peer page shows it.
func (c Client) FetchPeerDetail(ctx context.Context, name string) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("missing peer name")
	}
	return c.getJSON(ctx, "/api/peers/"+url.PathEscape(name), maxPeerDetailBytes, "peer detail")
}

// FetchPeerRoutes reads one page of GET /api/peers/{name}/routes. dir is
// protocol (imports), export or noexport; the target validates all parameters
// again and clamps the page size.
func (c Client) FetchPeerRoutes(ctx context.Context, name, dir string, offset, limit int) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("missing peer name")
	}
	q := url.Values{}
	q.Set("dir", dir)
	q.Set("offset", strconv.Itoa(offset))
	q.Set("limit", strconv.Itoa(limit))
	return c.getJSON(ctx, "/api/peers/"+url.PathEscape(name)+"/routes?"+q.Encode(), maxPeerRoutesBytes, "peer routes")
}

// maxModelBytes is 4 MiB because nothing caps a prefix or AS set: an IRR cone
// comes back in full, and 60,000 IPv6 entries encode to about 2.5 MB.
const maxModelBytes = 4 << 20

type ModelCollection struct {
	Name string
	Path string
}

// ModelCollections is the whitelist a model read resolves through: a caller names
// a collection, never a path, so no read can widen into another endpoint.
var ModelCollections = [...]ModelCollection{
	{Name: "policies", Path: "/api/model/policies"},
	{Name: "prefix-sets", Path: "/api/model/prefix-sets"},
	{Name: "as-sets", Path: "/api/model/as-sets"},
	{Name: "communities", Path: "/api/model/communities"},
	{Name: "static-routes", Path: "/api/model/static-routes"},
	{Name: "peer-templates", Path: "/api/model/peer-templates"},
}

func ModelCollectionPath(collection string) (string, bool) {
	for _, c := range ModelCollections {
		if c.Name == collection {
			return c.Path, true
		}
	}
	return "", false
}

// FetchModel returns ErrNotOffered for a target that does not know the route,
// such as an older Birdy that redirects to its login.
func (c Client) FetchModel(ctx context.Context, collection string) ([]byte, error) {
	path, ok := ModelCollectionPath(collection)
	if !ok {
		return nil, fmt.Errorf("remote Birdy does not serve the model collection %q", collection)
	}
	return c.getJSON(ctx, path, maxModelBytes, "model "+collection)
}

var lookingGlassParams = [...]string{"type", "target", "all", "offset", "limit", "table", "tables", "sessions"}

// maxLookingGlassBytes is 4 MiB because the 500-route page clamp, with decoded
// communities, puts a community-heavy IPv6 page past 1 MiB.
const maxLookingGlassBytes = 4 << 20

// FetchLookingGlass returns ErrNotOffered when the target lacks /api/lg or answers
// with something other than JSON.
func (c Client) FetchLookingGlass(ctx context.Context, query url.Values) ([]byte, error) {
	params := url.Values{}
	for _, name := range lookingGlassParams {
		if values, ok := query[name]; ok {
			params[name] = values
		}
	}
	path := "/api/lg"
	if encoded := params.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return c.getJSON(ctx, path, maxLookingGlassBytes, "looking glass")
}

// maxRPKIBytes and maxBMPBytes stay at 1 MiB: the invalid-route page clamps at
// 500 routes, and a station list with one row per protocol fits in the same budget.
const (
	maxRPKIBytes = 1 << 20
	maxBMPBytes  = 1 << 20
)

// FetchRPKI returns ErrNotOffered when the target does not know /api/rpki.
func (c Client) FetchRPKI(ctx context.Context, offset, limit int) ([]byte, error) {
	q := url.Values{}
	q.Set("offset", strconv.Itoa(offset))
	q.Set("limit", strconv.Itoa(limit))
	return c.getJSON(ctx, "/api/rpki?"+q.Encode(), maxRPKIBytes, "RPKI state")
}

// FetchBMP returns ErrNotOffered when the target does not know /api/bmp.
func (c Client) FetchBMP(ctx context.Context) ([]byte, error) {
	return c.getJSON(ctx, "/api/bmp", maxBMPBytes, "BMP state")
}

// maxChangeStateBytes and maxHistoryBytes stay at 1 MiB: the history carries table
// rows only, because a stored config stays on the router that applied it.
const (
	maxChangeStateBytes = 1 << 20
	maxHistoryBytes     = 1 << 20
)

// FetchChanges leaves the candidate config text out on purpose: it needs its own
// masking and download path before it may travel.
func (c Client) FetchChanges(ctx context.Context) ([]byte, error) {
	return c.getJSON(ctx, "/api/changes", maxChangeStateBytes, "change state")
}

// FetchConfigHistory carries rows only; the pager is built here so that no link
// the target wrote reaches a page.
func (c Client) FetchConfigHistory(ctx context.Context, offset, limit int) ([]byte, error) {
	q := url.Values{}
	q.Set("offset", strconv.Itoa(offset))
	q.Set("limit", strconv.Itoa(limit))
	return c.getJSON(ctx, "/api/changes/history?"+q.Encode(), maxHistoryBytes, "apply history")
}

// getJSON performs one bounded, token-authenticated GET and returns the body
// of a 200 JSON answer. Errors never quote the target URL or the answer's own
// bytes: they reach a page and the relayed JSON.
func (c Client) getJSON(ctx context.Context, pathAndQuery string, maxBytes int64, what string) ([]byte, error) {
	resp, err := c.remoteGet(ctx, pathAndQuery, "birdy-federation")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("the remote Birdy rejected the instance token (HTTP 401)")
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, ErrNotOffered
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("remote Birdy returned HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return nil, ErrNotOffered
	}
	body, overLimit, err := readRemoteAnswer(resp.Body, maxBytes)
	if err != nil {
		return nil, err
	}
	if overLimit {
		return nil, fmt.Errorf("remote %s exceeds %d KiB", what, maxBytes>>10)
	}
	return body, nil
}

// describeTransportError classifies instead of wrapping, because the raw error
// quotes the target URL, the dialled address or a redirect's Location.
func describeTransportError(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	var dnsErr *net.DNSError
	var netErr net.Error
	var recordErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var certErr *tls.CertificateVerificationError
	switch {
	case errors.Is(err, errBlockedAddr):
		// The dialer's refusal wraps the refused address, which a page may not see.
		return errBlockedAddr
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return errors.New("the target did not answer in time")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errors.New("the target refused the connection")
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return errors.New("the target is unreachable")
	case errors.As(err, &dnsErr):
		return errors.New("the target's host name did not resolve")
	case errors.As(err, &recordErr), errors.As(err, &alertErr), errors.As(err, &certErr):
		return errors.New("the TLS handshake with the target failed")
	default:
		return errors.New("the connection to the target failed")
	}
}
