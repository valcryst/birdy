package configmap

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// PeerSwitch is one BGP switch birdy writes as a bare "key;" statement and turns
// off by removing that statement.
type PeerSwitch uint8

const (
	// PeerSwitchPassive keeps BIRD from starting the session on its own.
	PeerSwitchPassive PeerSwitch = iota + 1

	// PeerSwitchBFD runs BFD for the session.
	PeerSwitchBFD

	// PeerSwitchRRClient marks the peer as a route-reflector client.
	PeerSwitchRRClient

	// PeerSwitchTTLSecurity turns on GTSM.
	PeerSwitchTTLSecurity
)

// peerSwitchKeys is the one spelling of each switch: the updater writes and
// finds these words, and the projection classifies statements by them.
var peerSwitchKeys = []struct {
	kind PeerSwitch
	key  []string
}{
	{kind: PeerSwitchPassive, key: []string{"passive"}},
	{kind: PeerSwitchBFD, key: []string{"bfd"}},
	{kind: PeerSwitchRRClient, key: []string{"rr", "client"}},
	{kind: PeerSwitchTTLSecurity, key: []string{"ttl", "security"}},
}

// Key returns the leading words of a statement that sets the switch.
func (s PeerSwitch) Key() []string {
	for _, entry := range peerSwitchKeys {
		if entry.kind == s {
			return entry.key
		}
	}
	return nil
}

// Field names the option the way a draft refusal reports it.
func (s PeerSwitch) Field() string {
	return strings.Join(s.Key(), " ")
}

// PeerSwitchShape is how one statement states a switch.
type PeerSwitchShape uint8

const (
	// PeerSwitchBare is the shape birdy writes, e.g. "passive;".
	PeerSwitchBare PeerSwitchShape = iota + 1

	// PeerSwitchBlock is a block such as "bfd { ... };", which enables the switch
	// but carries options the bare form does not.
	PeerSwitchBlock

	// PeerSwitchValued carries words behind the key, e.g. "passive off;".
	PeerSwitchValued
)

// PeerSwitchStatement is one statement of a block that sets a switch birdy
// writes. The updater and the peer form read this classification instead of the
// statement text, so both agree on which switch a comment or a second word sets.
type PeerSwitchStatement struct {
	Switch PeerSwitch
	Shape  PeerSwitchShape
	// Text is the statement as written, its block excluded.
	Text          string
	Origin        ValueOrigin
	InheritedFrom string
	Span          birdcfg.Span
}

// Reason names why the statement is not the bare form the updater writes back,
// empty for PeerSwitchBare.
func (s PeerSwitchStatement) Reason() string {
	switch {
	case s.Shape == PeerSwitchBare:
		return ""
	case s.Switch == PeerSwitchBFD && s.Shape == PeerSwitchBlock:
		return reasonBFDBlock
	case s.Shape == PeerSwitchBlock:
		return reasonOptionShape
	}
	return reasonSwitchValue
}

// classifyPeerSwitch reads a statement as a switch birdy writes. The parsed
// words decide, so a comment between them or spacing does not change the
// reading.
func classifyPeerSwitch(src string, node *birdcfg.Node) (PeerSwitchStatement, bool) {
	words := statementWords(node)
	kind, ok := peerSwitchOf(words)
	if !ok {
		return PeerSwitchStatement{}, false
	}
	statement := PeerSwitchStatement{
		Switch: kind,
		Text:   statementText(src, node),
		Origin: OriginLocal,
		Span:   node.Span,
	}
	switch {
	case len(words) > len(kind.Key()):
		statement.Shape = PeerSwitchValued
	case isBlock(src, node):
		statement.Shape = PeerSwitchBlock
	default:
		statement.Shape = PeerSwitchBare
	}
	return statement, true
}

func peerSwitchOf(words []string) (PeerSwitch, bool) {
	for _, entry := range peerSwitchKeys {
		if wordsStartWith(words, entry.key) {
			return entry.kind, true
		}
	}
	return 0, false
}

// inheritedSwitchStatements re-stamps a template's switches as inherited, so a
// peer's list says where each statement actually stands.
func inheritedSwitchStatements(entries []PeerSwitchStatement, template string) []PeerSwitchStatement {
	out := make([]PeerSwitchStatement, 0, len(entries))
	for _, entry := range entries {
		entry.Origin = OriginInherited
		entry.InheritedFrom = template
		out = append(out, entry)
	}
	return out
}
