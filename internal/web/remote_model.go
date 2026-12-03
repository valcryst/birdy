package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/floreabogdan/birdy/internal/federation"
)

// Sentences a model page shows when the selected instance cannot answer. They
// are values rather than inline strings so the page and the JSON read of the
// same collection cannot describe the same failure twice.
var (
	// errRemoteInstanceGone: the instance cookie names a router that is no longer
	// in the list, or the lookup itself failed. Either way there is nothing to
	// read here.
	errRemoteInstanceGone = errors.New("the selected Birdy instance no longer exists")
	// errRemoteModelPayload: a 200 whose body is not the collection's view. The
	// decoder's own message stays out: it quotes payload bytes.
	errRemoteModelPayload = errors.New("the remote Birdy returned invalid model data")
)

// remoteState is the part of a page view that exists only when a central Birdy
// renders another router's data. Both fields stay out of the JSON: the JSON is
// the federation contract, and a token holder reads the model, not this
// instance's view of some third router.
type remoteState struct {
	Remote    bool   `json:"-"`
	RemoteErr string `json:"-"`
}

// IsRemote lets isRemoteView recognise every view that embeds remoteState
// without naming its concrete type.
func (r remoteState) IsRemote() bool { return r.Remote }

// modelCollection is one collection the model pages render: everything this
// instance has to agree on about it. name is the federation client's collection
// key and the key of the JSON contract, page is the browser route that renders
// it. One row per collection is what keeps the page, the guard, the host
// exemption, the token route and the payload check from drifting apart.
type modelCollection struct {
	name string
	page string
	// keys are the fields a collection's answer has to carry. A proxy, an older
	// target or a newer one that renamed a field can answer 200 with
	// application/json and a body that is not the collection; decoding that into
	// the view succeeds and leaves an empty list, which would render as "no
	// policies" and relay as empty data. Requiring the keys turns an incomplete
	// envelope into a refusal. The value behind a required key may be null or []:
	// an empty collection is data, not a broken answer.
	keys []string
	// strict lists the required keys whose value must not be null. A null decodes
	// into the view's zero value, so the page would state something the target
	// never said: bgpq4 would read false for a target that never answered, and the
	// page would describe a router with IRR expansion as having none.
	strict []string
	// rows lists the required keys that hold a list of objects. A null element
	// decodes into the element type's zero value, so {"routes":[null]} would draw
	// and relay a route the target never named: a row with no prefix, no action
	// and no next hop. Null or [] for the list itself stays data, as everywhere
	// else; only an element has to be an object.
	rows []string
}

var modelCollections = [...]modelCollection{
	{name: "policies", page: "/policies", keys: []string{"imports", "exports", "inUse", "templateUse", "setNames"}, rows: []string{"imports", "exports"}},
	{name: "prefix-sets", page: "/library/prefix-sets", keys: []string{"sets", "inUse"}, rows: []string{"sets"}},
	{name: "as-sets", page: "/library/as-sets", keys: []string{"sets", "inUse", "bgpq4"}, strict: []string{"bgpq4"}, rows: []string{"sets"}},
	{name: "communities", page: "/library/communities", keys: []string{"defs"}, rows: []string{"defs"}},
	{name: "static-routes", page: "/library/static-routes", keys: []string{"routes"}, rows: []string{"routes"}},
}

// modelCollectionFor returns the table row for one collection name. Everything
// that names a collection goes through it, so a name the table does not carry
// cannot reach the guard, the host exemption or the payload check.
func modelCollectionFor(name string) (modelCollection, bool) {
	for _, c := range modelCollections {
		if c.name == name {
			return c, true
		}
	}
	return modelCollection{}, false
}

// apiPath comes from the federation's own list so this side cannot invent a
// route the client never reads.
func (c modelCollection) apiPath() (string, bool) {
	return federation.ModelCollectionPath(c.name)
}

func (c modelCollection) apiPattern() (string, bool) {
	path, ok := c.apiPath()
	if !ok {
		return "", false
	}
	return "GET " + path, true
}

// modelCollectionAt returns the collection one mux pattern serves, which is how
// a single handler answers all five token reads.
func modelCollectionAt(pattern string) (modelCollection, bool) {
	for _, c := range modelCollections {
		if api, ok := c.apiPattern(); ok && api == pattern {
			return c, true
		}
	}
	return modelCollection{}, false
}

// checkModelPayload reports whether body is the envelope of one collection. It is
// a separate decode from the one into the view because json.Unmarshal has no
// notion of a required field: null, {} and any unrelated object all unmarshal
// cleanly into whatever struct they are given.
func checkModelPayload(body []byte, shape modelCollection) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("decode the envelope: %w", err)
	}
	for _, key := range shape.keys {
		if _, ok := envelope[key]; !ok {
			return fmt.Errorf("the payload has no %q field", key)
		}
	}
	for _, key := range shape.strict {
		if value, ok := envelope[key]; !ok || isJSONNull(value) {
			return fmt.Errorf("the payload has no usable %q field", key)
		}
	}
	for _, key := range shape.rows {
		var rows []json.RawMessage
		if err := json.Unmarshal(envelope[key], &rows); err != nil {
			return fmt.Errorf("the payload's %q field is not a list", key)
		}
		for i, row := range rows {
			if isJSONNull(row) {
				return fmt.Errorf("the payload's %q field holds a null element at index %d", key, i)
			}
		}
	}
	return nil
}

// isJSONNull matches the literal null, which json.Unmarshal would otherwise read
// as "leave the destination alone".
func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// remoteModelView never quotes the target URL: the caller prefixes the clause.
// After an error v holds a partial decode and must not be rendered.
func (s *Server) remoteModelView(r *http.Request, collection string, v any) error {
	id := selectedInstanceID(r)
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
		return errRemoteInstanceGone
	}
	if !ok {
		return errRemoteInstanceGone
	}
	shape, ok := modelCollectionFor(collection)
	if !ok {
		// A name with no row is a wiring mistake in this instance, not the target's:
		// refuse before dialling.
		s.log.Error("no payload shape for the remote model collection", "collection", collection)
		return errRemoteModelPayload
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchModel(ctx, collection)
	if err != nil {
		return err
	}
	if err := checkModelPayload(body, shape); err != nil {
		s.log.Error("incomplete remote model payload", "collection", collection, "instance", id, "error", err)
		return errRemoteModelPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote model payload", "collection", collection, "instance", id, "error", err)
		return errRemoteModelPayload
	}
	return nil
}

// handleModelAPI serves one model collection to a central Birdy, which is the
// one writer behind all five token routes. The route the mux matched names the
// collection, and the dispatch below is by name, so the table stays the only
// inventory of what exists.
func (s *Server) handleModelAPI(w http.ResponseWriter, r *http.Request) {
	collection, ok := modelCollectionAt(r.Pattern)
	if !ok {
		s.serverError(w, "resolve the model collection route", fmt.Errorf("no model collection is served at %q", r.Pattern))
		return
	}
	switch collection.name {
	case "policies":
		s.apiModelPolicies(w, r)
	case "prefix-sets":
		s.apiModelPrefixSets(w, r)
	case "as-sets":
		s.apiModelASSets(w, r)
	case "communities":
		s.apiModelCommunities(w, r)
	case "static-routes":
		s.apiModelStaticRoutes(w, r)
	default:
		// A row without a writer would answer with an empty 200, which a central
		// Birdy would relay as an empty collection. Say so instead.
		s.serverError(w, "serve the model collection", fmt.Errorf("no writer for the model collection %q", collection.name))
	}
}
