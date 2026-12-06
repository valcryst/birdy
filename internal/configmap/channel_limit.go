package configmap

import "github.com/valcryst/birdy-ng/internal/birdcfg"

// ImportLimitProblem says why a draft may not change the import limit of the
// session's channel of a family, or returns "" when it may. A limit that names an
// action, is "off" or a symbol, or is set twice stays as written: rewriting it to a
// plain number would drop the action, since BIRD applies disable when a limit names
// none. The same holds when the block's template inheritance is unresolved or an
// include may state the limit, because then birdy cannot see what it would replace.
func (s BGPSession) ImportLimitProblem(family string) (string, birdcfg.Span) {
	if s.InheritanceProblem != "" {
		return s.InheritanceProblem, s.Span
	}
	if s.policyHidden != nil {
		return s.policyHidden.Reason, s.policyHidden.Span
	}
	for _, channel := range s.Channels {
		if channel.Family != family {
			continue
		}
		if channel.ImportPolicy.Issue == PolicyIssueIncluded {
			return channel.ImportPolicy.Construct.Reason, channel.ImportPolicy.Construct.Span
		}
		if channel.ImportLimit.Origin == OriginUnsupported {
			return channel.ImportLimit.Reason, channel.ImportLimit.Span
		}
	}
	return "", birdcfg.Span{}
}
