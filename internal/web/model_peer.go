package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
	"github.com/floreabogdan/birdy/internal/federation"
)

const (
	// maxModelPeerBodyBytes covers one address in a JSON object with room for
	// whitespace. A body that needs more is not this contract's.
	maxModelPeerBodyBytes = 1 << 10

	modelPeerMissingMessage    = "The config files declare no peer with that name."
	modelPeerAmbiguousMessage  = "The config declares this peer more than once, so no draft can address it."
	modelPeerUnreadableMessage = "The target cannot read its config files; review them on the target."
	modelPeerNativeMessage     = "This Birdy runs in native mode; peer changes are staged from the config files in adaptive mode only."
	modelPeerBodyMessage       = "A peer change is one JSON object holding a neighbor address."
	modelPeerNeighborMessage   = "A neighbor must be a single IPv4 or IPv6 address."
	modelPeerInheritedMessage  = "The peer states no neighbor address of its own, so this contract has none to rewrite."
	modelPeerBlockedMessage    = "The config refuses this change; review the peer on the target for details."
	modelPeerLockedMessage     = "Another config operation holds the config lock; nothing was saved."
)

var (
	// errModelPeerAmbiguous reports a name the files declare more than once.
	// A draft addresses a peer by name, so neither block can be changed.
	errModelPeerAmbiguous  = errors.New("model peer: the config declares the peer more than once")
	errModelPeerUnreadable = errors.New("model peer: the config files cannot be read")
)

type modelPeerReading struct {
	peer federation.ModelPeer
	// own reports whether the peer states the address itself, which is the only
	// statement a draft may rewrite.
	own     bool
	refusal string
}

func (s *Server) apiModelPeer(w http.ResponseWriter, r *http.Request) {
	if !s.serveModelPeerContract(w) {
		return
	}
	name := r.PathValue("name")
	reading, err := s.readModelPeer(name)
	if err != nil {
		s.writeModelPeerReadError(w, name, err)
		return
	}
	writeJSON(w, reading.peer)
}

func (s *Server) apiModelPeerSave(w http.ResponseWriter, r *http.Request) {
	if s.readOnly {
		writeJSONError(w, http.StatusForbidden, readOnlyRefusal)
		return
	}
	neighbor, ok := decodeModelPeerChange(w, r)
	if !ok {
		return
	}
	if !s.serveModelPeerContract(w) {
		return
	}
	release, ok := s.lockModelPeerSave(w)
	if !ok {
		return
	}
	defer release()
	name := r.PathValue("name")
	reading, err := s.readModelPeer(name)
	if err != nil {
		s.writeModelPeerReadError(w, name, err)
		return
	}
	switch {
	case reading.refusal != "":
		writeJSONError(w, http.StatusConflict, reading.refusal)
		return
	case !reading.own:
		writeJSONError(w, http.StatusConflict, modelPeerInheritedMessage)
		return
	}
	change := configmap.PeerDraft{Name: reading.peer.Name, Kind: configmap.ChangeUpdate, Neighbor: &neighbor}
	outcome, err := s.saveAdaptivePeerChange(r, change, nil)
	if err != nil {
		// Candidate diagnostics can quote config secrets.
		s.log.Error("cannot stage remote peer draft", "peer", name)
		writeJSONError(w, http.StatusInternalServerError, "The target could not save the config draft.")
		return
	}
	s.writeModelPeerSaveOutcome(w, change, outcome)
}

// Parser diagnostics and blockers can quote source text; only fixed verdicts cross the wire.
func (s *Server) writeModelPeerSaveOutcome(w http.ResponseWriter, change configmap.PeerDraft, outcome adaptiveSaveOutcome) {
	switch {
	case outcome.Err != "":
		// The parse message quotes the config line, which can hold a session password,
		// so the log names the operation and the peer only.
		s.log.Warn("cannot read the config files for the peer change", "peer", change.Name)
		writeJSONError(w, http.StatusConflict, modelPeerUnreadableMessage)
	case len(outcome.Blockers) != 0:
		writeJSONError(w, http.StatusConflict, modelPeerBlockedMessage)
	case outcome.Why != "":
		writeJSONError(w, http.StatusConflict, outcome.Why)
	default:
		writeJSON(w, federation.ModelPeerSaved{
			Name: change.Name, Neighbor: *change.Neighbor, Revision: outcome.Revision,
		})
	}
}

// Native model rows are not a fallback for a contract that edits source statements.
func (s *Server) serveModelPeerContract(w http.ResponseWriter) bool {
	adaptive, ok := s.adaptiveConfigMode(w)
	if !ok {
		return false
	}
	if !adaptive {
		writeJSONError(w, http.StatusConflict, modelPeerNativeMessage)
		return false
	}
	return true
}

func (s *Server) readModelPeer(name string) (modelPeerReading, error) {
	source, err := s.readAdaptiveConfig()
	if err != nil {
		return modelPeerReading{}, fmt.Errorf("%w: %w", errModelPeerUnreadable, err)
	}
	peer, found, problem := adaptivePeerByName(source, name)
	switch {
	case problem != "":
		return modelPeerReading{}, errModelPeerAmbiguous
	case !found:
		return modelPeerReading{}, errAdaptivePeerMissing
	}
	status, _, hasDraft, err := s.adaptiveStoredDraft(source)
	if err != nil {
		return modelPeerReading{}, err
	}
	var draft *adaptiveDraftStatus
	if hasDraft {
		draft = &status
	}
	own := peer.Neighbor.Origin == configmap.OriginLocal
	refusal := adaptivePeerRefusal(adaptiveAuthorship(source), draft)
	// A draft written against other files is refused by the save path, so the read
	// must not offer what that path would reject.
	stale := hasDraft && status.Stale
	reading := modelPeerReading{
		peer:    federation.ModelPeer{Name: peer.Name, Editable: own && refusal == "" && !s.readOnly && !stale},
		own:     own,
		refusal: refusal,
	}
	if own {
		reading.peer.Neighbor = peer.Neighbor.Value
	}
	return reading, nil
}

// writeModelPeerReadError answers a read failure with a verdict only. The parser's
// message quotes the config line, which can hold a session password, so the cause
// stays out of the response and out of the log.
func (s *Server) writeModelPeerReadError(w http.ResponseWriter, name string, err error) {
	switch {
	case errors.Is(err, errAdaptivePeerMissing):
		writeJSONError(w, http.StatusNotFound, modelPeerMissingMessage)
	case errors.Is(err, errModelPeerAmbiguous):
		writeJSONError(w, http.StatusConflict, modelPeerAmbiguousMessage)
	case errors.Is(err, errModelPeerUnreadable):
		s.log.Warn("cannot read the config files for the peer contract", "peer", name)
		writeJSONError(w, http.StatusConflict, modelPeerUnreadableMessage)
	default:
		s.serverError(w, "read the model peer", err)
	}
}

// The store lock also excludes mode switches in other processes.
func (s *Server) lockModelPeerSave(w http.ResponseWriter) (func(), bool) {
	s.applyMu.Lock()
	release, err := s.store.LockConfigOperation()
	if err != nil {
		s.log.Warn("cannot lock config operation", "error", err)
		s.applyMu.Unlock()
		writeJSONError(w, http.StatusConflict, modelPeerLockedMessage)
		return nil, false
	}
	return func() {
		release()
		s.applyMu.Unlock()
	}, true
}

// Decoder errors can quote request bytes; return a fixed verdict instead.
func decodeModelPeerChange(w http.ResponseWriter, r *http.Request) (string, bool) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxModelPeerBodyBytes))
	decoder.DisallowUnknownFields()
	var change federation.ModelPeerChange
	if err := decoder.Decode(&change); err != nil {
		writeJSONError(w, http.StatusBadRequest, modelPeerBodyMessage)
		return "", false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeJSONError(w, http.StatusBadRequest, modelPeerBodyMessage)
		return "", false
	}
	neighbor := strings.TrimSpace(change.Neighbor)
	if !isAddress(neighbor) {
		writeJSONError(w, http.StatusBadRequest, modelPeerNeighborMessage)
		return "", false
	}
	return neighbor, true
}
