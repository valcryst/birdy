package configmap

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

func (u *draftBuilder) applyStaticRoutes(routes []StaticRouteDraft) {
	for _, draft := range routes {
		object := "route " + draft.Prefix + " in " + draft.Protocol
		if !u.claim("static:"+draft.Protocol+"/"+draft.Prefix, object, "") {
			continue
		}
		ref, ok := u.resolve(declaration{kind: declareProtocol, proto: "static", name: draft.Protocol}, object, "", reasonProtocolMissing)
		if !ok {
			continue
		}
		switch draft.Kind {
		case ChangeUpdate:
			u.updateStaticRoute(draft, ref, object)
		case ChangeCreate:
			u.createStaticRoute(draft, ref, object)
		case ChangeDelete:
			u.deleteStaticRoute(draft, ref, object)
		default:
			u.block(object, "", reasonKindUnknown, birdcfg.Span{})
		}
	}
}

func staticRouteNodes(ref blockRef, prefix string) []*birdcfg.Node {
	var nodes []*birdcfg.Node
	for _, child := range ref.node.Body {
		words := statementWords(child)
		if len(words) >= 2 && words[0] == "route" && words[1] == prefix {
			nodes = append(nodes, child)
		}
	}
	return nodes
}

func (u *draftBuilder) updateStaticRoute(draft StaticRouteDraft, ref blockRef, object string) {
	nodes := staticRouteNodes(ref, draft.Prefix)
	if len(nodes) != 1 {
		u.blockStaticRouteCount(nodes, object)
		return
	}
	route, ok := projectStaticRoute(ref.source(), nodes[0])
	if !ok || len(route.Unsupported) != 0 || route.Action.Origin != OriginLocal {
		// The projection reads the statement the way a form shows it, so its own
		// report names why this route carries more than birdy's model holds.
		u.block(object, "", staticRouteReason(route, ok), nodes[0].Span)
		return
	}
	statement, problem := staticRouteStatement(draft)
	if problem != "" {
		u.block(object, "", problem, birdcfg.Span{})
		return
	}
	u.replaceSpan(ref, nodes[0].Span, statement, object, "")
}

func (u *draftBuilder) createStaticRoute(draft StaticRouteDraft, ref blockRef, object string) {
	if problem := staticFamilyProblem(ref, draft.Prefix); problem != "" {
		u.block(object, "", problem, ref.node.Span)
		return
	}
	if len(staticRouteNodes(ref, draft.Prefix)) != 0 {
		u.block(object, "", reasonStaticRouteExists, ref.node.Span)
		return
	}
	statement, problem := staticRouteStatement(draft)
	if problem != "" {
		u.block(object, "", problem, birdcfg.Span{})
		return
	}
	u.insertStatement(ref, statement, object, "")
}

func (u *draftBuilder) deleteStaticRoute(draft StaticRouteDraft, ref blockRef, object string) {
	nodes := staticRouteNodes(ref, draft.Prefix)
	if len(nodes) != 1 {
		u.blockStaticRouteCount(nodes, object)
		return
	}
	u.edits = append(u.edits, deleteStatement(blockRef{file: ref.file, node: nodes[0]}))
}

func (u *draftBuilder) blockStaticRouteCount(nodes []*birdcfg.Node, object string) {
	if len(nodes) == 0 {
		u.block(object, "", reasonStaticRouteMissing, birdcfg.Span{})
		return
	}
	u.block(object, "", reasonStaticRouteDup, nodes[1].Span)
}

// staticRouteReason names why a route statement cannot be rewritten in place: the
// projection reports the first shape it could not carry.
func staticRouteReason(route StaticRoute, ok bool) string {
	if !ok {
		return reasonStaticRouteShape
	}
	if len(route.Unsupported) != 0 {
		return route.Unsupported[0].Reason
	}
	return route.Action.Reason
}

// staticRouteStatement renders one route the way birdy's static model spells it, or
// names why the draft cannot be written.
func staticRouteStatement(draft StaticRouteDraft) (string, string) {
	if problem := validateDraftValue(valuePrefix, draft.Prefix); problem != "" {
		return "", problem
	}
	switch draft.Action {
	case StaticRouteVia:
		if problem := validateDraftValue(valueAddress, draft.NextHop); problem != "" {
			return "", problem
		}
		return "route " + draft.Prefix + " via " + draft.NextHop + ";", ""
	case StaticRouteBlackhole:
		return staticActionStatement(draft, "blackhole")
	case StaticRouteDrop:
		return staticActionStatement(draft, "drop")
	case StaticRouteUnreachable:
		return staticActionStatement(draft, "unreachable")
	case StaticRouteReject:
		return staticActionStatement(draft, "reject")
	case StaticRouteProhibit:
		return staticActionStatement(draft, "prohibit")
	}
	return "", reasonStaticAction
}

// staticActionStatement renders an action that installs the route without a next
// hop, and refuses a draft that carries one.
func staticActionStatement(draft StaticRouteDraft, verb string) (string, string) {
	if draft.NextHop != "" {
		return "", reasonStaticNextHop
	}
	return "route " + draft.Prefix + " " + verb + ";", ""
}

// staticFamilyProblem reports why a route of this prefix does not belong in the
// static protocol, or an empty string when it does. A protocol without a channel
// takes the route as it is.
func staticFamilyProblem(ref blockRef, prefix string) string {
	family := staticChannelFamily(ref)
	if family == "" || family == prefixFamily(prefix) {
		return ""
	}
	return reasonStaticFamily
}

func staticChannelFamily(ref blockRef) string {
	for _, child := range ref.node.Body {
		if key := headKey(child); key == "ipv4" || key == "ipv6" {
			return key
		}
	}
	return ""
}

func prefixFamily(prefix string) string {
	if strings.Contains(prefix, ":") {
		return "ipv6"
	}
	return "ipv4"
}
