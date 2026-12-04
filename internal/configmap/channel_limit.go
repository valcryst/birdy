package configmap

import "github.com/floreabogdan/birdy/internal/birdcfg"

// ImportLimitProblem says why a draft may not change the import limit of the
// session's channel of a family, or returns "" when it may. A limit that names an
// action, is "off" or a symbol, or is set twice stays as written: rewriting it to a
// plain number would drop the action, since BIRD applies disable when a limit names
// none. A limit that an include or an unresolved template may state is not visible
// here, so the verdict does not cover it. The span points at the statement.
func (s BGPSession) ImportLimitProblem(family string) (string, birdcfg.Span) {
	for _, channel := range s.Channels {
		if channel.Family == family && channel.ImportLimit.Origin == OriginUnsupported {
			return channel.ImportLimit.Reason, channel.ImportLimit.Span
		}
	}
	return "", birdcfg.Span{}
}
