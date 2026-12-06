package web

import "github.com/valcryst/birdy-ng/internal/configmap"

// adaptivePeerLocalASValue fills the read-only local AS field. The updater refuses a
// local AS on an update, so the form only shows the value the block or its template
// states and never writes it.
func adaptivePeerLocalASValue(v *adaptivePeerFormView, peer configmap.BGPSession) {
	if peer.LocalASAmbiguous() {
		v.LocalASOrigin = "The block states the local AS more than once; birdy does not pick one."
		return
	}
	value := peer.LocalAS
	switch value.Origin {
	case configmap.OriginLocal:
		v.LocalAS = value.Value
		v.LocalASWhere = value.Span.String()
	case configmap.OriginInherited:
		v.LocalAS = value.Value
		v.LocalASOrigin = "Comes from template " + value.InheritedFrom + "."
		v.LocalASWhere = value.Span.String()
	case configmap.OriginUnsupported:
		v.LocalASOrigin = "birdy cannot read the local AS: " + value.Reason
	default:
		v.LocalASOrigin = "The block states no local AS birdy can read."
	}
}
