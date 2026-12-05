package configmap

import (
	"fmt"
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

// draftTarget names one requested change the way a refusal reports it.
type draftTarget struct {
	object string
	field  string
}

// DraftBlocker names one change a draft asked for, the reason the updater refused
// to write it and, when there is a statement to look at, where it stands. The
// reason is a literal a form shows beside the field.
type DraftBlocker struct {
	Object string
	Field  string
	Reason string
	Span   birdcfg.Span
}

// String formats the blocker as "path:line:column: object field: reason", so a
// report an operator reads leads back to the file.
func (b DraftBlocker) String() string {
	message := b.Reason
	if target := strings.TrimSpace(b.Object + " " + b.Field); target != "" {
		message = target + ": " + message
	}
	if b.Span.File == "" {
		return message
	}
	return b.Span.String() + ": " + message
}

// UpdateError reports every change of one draft the updater refused. It comes
// without edits: a draft is applied as a whole, so a caller never writes the part
// that happened to be unambiguous.
type UpdateError struct {
	Blocked []DraftBlocker
}

func (e *UpdateError) Error() string {
	if len(e.Blocked) == 1 {
		return "adaptive update refused: " + e.Blocked[0].String()
	}
	return fmt.Sprintf("adaptive update refused, %d changes, first: %s",
		len(e.Blocked), e.Blocked[0].String())
}

// Reasons name what stands in the way of one draft change. Each is one literal so
// a message read in the UI greps back to its origin.
const (
	reasonPeerMissing         = "the config has no protocol bgp or template bgp with this name"
	reasonPeerAmbiguous       = "the config has both a peer and a template with this name"
	reasonNameDuplicate       = "the config declares this name more than once"
	reasonNameTaken           = "the config already declares this name"
	reasonObjectMissing       = "the config has no such object"
	reasonProtocolMissing     = "the config has no protocol of this type"
	reasonProtocolAmbiguous   = "the config has several blocks of this type and none of them is named"
	reasonTemplateNotBGP      = "the template is not a template bgp block"
	reasonKindUnknown         = "the change is neither an update, a create nor a delete"
	reasonUpdateEmpty         = "the draft changes no field"
	reasonCreateNeedsNeighbor = "a new peer needs a neighbor address"
	reasonCreateNeedsRemoteAS = "a new peer needs a remote AS number"
	reasonCreateNeedsStation  = "a new BMP station needs a station address and a port"
	reasonCreateNeedsRPKIName = "a new protocol rpki block needs a name"
	reasonCreateNeedsRemote   = "a new protocol rpki block needs a cache address and a port"
	reasonCreateNeedsChannel  = "a new protocol rpki block needs at least one roa4 or roa6 channel"
	reasonTableUndeclared     = "the config declares no table with this name"
	reasonTableFamily         = "the name is declared for another network type"
	reasonRTRPort             = "BIRD takes an RTR port between 1 and 65535"
	reasonStationPort         = "BIRD takes a station port between 1 and 65535"
	reasonBufferLimitRange    = "BIRD takes a tx buffer limit of at least 1 megabyte"
	reasonEBGPPolicyMissing   = "BIRD 3 rejects an eBGP channel without an explicit policy, and the template states none: enter all, none or filter NAME"
	reasonEBGPPolicyRemoval   = "removing this statement leaves an eBGP channel without an explicit policy, which BIRD 3 rejects, and the template states none"
	reasonRemoveNothing       = "the channel states no such option itself, so there is nothing to remove"
	reasonRemoveAndSet        = "the draft removes and sets the same channel option"
	reasonUpdateCreateField   = "an update cannot carry a field only a create writes"
	reasonDeleteField         = "a delete carries no field values"
	reasonValueAddress        = "the value is not a single IPv4 or IPv6 address"
	reasonValueNumber         = "the value is not a number"
	reasonValueWord           = "the value is not a single word"
	reasonValueQuoted         = "the value cannot stand in a quoted string"
	reasonValuePrefix         = "the value is not a single prefix"
	reasonValueCommunity      = "the value is not a single community tuple"
	reasonValueSetEntry       = "the value is not an element of a prefix set or an AS set"
	reasonOptionShape         = "the statement's shape is not the one birdy writes back"
	reasonSwitchValue         = "the option carries a value birdy does not model"
	reasonTemplateSetsOption  = "the template this peer declares from sets the same option"
	reasonFilterMissing       = "the config has no filter with this name"
	reasonFilterForward       = "the filter is declared after this protocol, and BIRD resolves a filter name only above the statement that uses it"
	reasonFilterInUse         = "a channel of the config still names this filter"
	reasonFilterChannel       = "the filter states another channel direction in its body, and a generated policy filter belongs only to the channel it states"
	reasonFilterMarker        = "the filter's body states a channel marker birdy cannot read, so no channel may reference it"
	reasonChannelFamily       = "the channel is neither ipv4 nor ipv6"
	reasonChannelFilterRef    = "the filter reference is neither all, none nor a filter name"
	reasonFilterBodyMissing   = "a filter create or update needs the body to write"
	reasonFilterBodySyntax    = "the body does not parse as filter statements"
	reasonFilterBodyEscape    = "the body closes the filter block and writes outside it"
	reasonFilterFile          = "the draft names a file the config does not read"
	reasonStaticRouteMissing  = "the protocol static block has no route with this prefix"
	reasonStaticRouteExists   = "the protocol static block already has a route with this prefix"
	reasonStaticRouteDup      = "the protocol static block has this route more than once"
	reasonStaticNextHop       = "this action takes no next hop"
	reasonStaticFamily        = "the route's address family is not the one the protocol declares"
	reasonSetKind             = "the entries do not classify as the set the name already declares"
	reasonNameInUse           = "another statement of the config uses this name"
	reasonRemoteShape         = "the remote statement carries options birdy does not write"
	reasonTimerShape          = "the timer statement does not carry a single number"
	reasonStationShape        = "the station statement is not an address with an optional port"
	reasonBufferShape         = "the tx buffer limit statement is not a single number"
	reasonBlockNoBody         = "the block has no braces to insert a statement into"
	reasonDuplicateDraft      = "the draft changes the same object twice"
	reasonCommentInSpan       = "the statement carries a comment birdy would drop"
	reasonNeighborInherited   = "the neighbor address comes from the template; a local AS would copy it into the peer"
	reasonAuthKeys            = "the block or its template uses TCP-AO keys; birdy writes only a plain password statement"
	reasonAuthType            = "the block or its template declares an authentication option birdy does not write"
)
