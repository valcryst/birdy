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

var (
	errRemoteInstanceGone = errors.New("the selected Birdy instance no longer exists")
	errRemoteModelPayload = errors.New("the remote Birdy returned invalid model data")
)

// remoteState is set only when a central Birdy renders another router's data.
// Both fields carry json:"-": the wire carries the model, not a view of a third router.
type remoteState struct {
	Remote    bool   `json:"-"`
	RemoteErr string `json:"-"`
}

// IsRemote makes isRemoteView work for any view embedding remoteState, without a
// case per type.
func (r remoteState) IsRemote() bool { return r.Remote }

// payloadShape is what an answer must carry: keys may hold null or [] (an empty
// collection is data), rows only objects (a null element would draw a row the
// target never named).
type payloadShape struct {
	keys   []string
	strict []string
	rows   []string
}

// modelCollection is one row per collection so the page, the guard, the host
// exemption, the token route and the payload check cannot drift apart.
type modelCollection struct {
	name string
	page string
	payloadShape
}

var modelCollections = [...]modelCollection{
	{name: "policies", page: "/policies", payloadShape: payloadShape{keys: []string{"imports", "exports", "inUse", "templateUse", "setNames"}, rows: []string{"imports", "exports"}}},
	{name: "prefix-sets", page: "/library/prefix-sets", payloadShape: payloadShape{keys: []string{"sets", "inUse"}, rows: []string{"sets"}}},
	{name: "as-sets", page: "/library/as-sets", payloadShape: payloadShape{keys: []string{"sets", "inUse", "bgpq4"}, strict: []string{"bgpq4"}, rows: []string{"sets"}}},
	{name: "communities", page: "/library/communities", payloadShape: payloadShape{keys: []string{"defs"}, rows: []string{"defs"}}},
	{name: "static-routes", page: "/library/static-routes", payloadShape: payloadShape{keys: []string{"routes"}, rows: []string{"routes"}}},
	{name: "peer-templates", page: "/peers/templates", payloadShape: payloadShape{keys: []string{"templates", "usage"}, rows: []string{"templates"}}},
}

// Every collection-name lookup goes through the table, so a name it does not
// carry cannot reach the guard, the host exemption or the payload check.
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

func modelCollectionAt(pattern string) (modelCollection, bool) {
	for _, c := range modelCollections {
		if api, ok := c.apiPattern(); ok && api == pattern {
			return c, true
		}
	}
	return modelCollection{}, false
}

// checkPayload is a separate decode because json.Unmarshal has no notion of a
// required field: null, {} and an unrelated object all unmarshal cleanly. The
// fixed sentence callers answer with keeps the decoder's message out, since it
// quotes payload bytes.
func checkPayload(body []byte, shape payloadShape) error {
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
	if err := checkPayload(body, shape.payloadShape); err != nil {
		s.log.Error("incomplete remote model payload", "collection", collection, "instance", id, "error", err)
		return errRemoteModelPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote model payload", "collection", collection, "instance", id, "error", err)
		return errRemoteModelPayload
	}
	return nil
}

// handleModelAPI dispatches on the pattern the mux matched, so the collection
// table stays the only inventory of what is served.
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
	case "peer-templates":
		s.apiModelPeerTemplates(w, r)
	default:
		// A row without a writer would answer an empty 200, which a central Birdy
		// would relay as an empty collection.
		s.serverError(w, "serve the model collection", fmt.Errorf("no writer for the model collection %q", collection.name))
	}
}
