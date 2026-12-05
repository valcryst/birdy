package web

import (
	"net/http"

	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptiveSwitchSpec ties one switch birdy writes to the form input, the model
// field and the draft slot, which all have to name the same option.
type adaptiveSwitchSpec struct {
	input string
	label string
	kind  configmap.PeerSwitch
	model func(configmap.BGPSession) configmap.ModelValue
	draft func(*configmap.PeerDraft) **bool
}

// The updater writes these as "key;" and turns them off by removing the statement,
// so only the bare form is ever edited here.
var adaptiveSwitchSpecs = []adaptiveSwitchSpec{
	{input: "passive", label: "Passive", kind: configmap.PeerSwitchPassive,
		model: func(s configmap.BGPSession) configmap.ModelValue { return s.Passive },
		draft: func(d *configmap.PeerDraft) **bool { return &d.Passive }},
	{input: "bfd", label: "BFD", kind: configmap.PeerSwitchBFD,
		model: func(s configmap.BGPSession) configmap.ModelValue { return s.BFD },
		draft: func(d *configmap.PeerDraft) **bool { return &d.BFD }},
	{input: "rrClient", label: "RR client", kind: configmap.PeerSwitchRRClient,
		model: func(s configmap.BGPSession) configmap.ModelValue { return s.RRClient },
		draft: func(d *configmap.PeerDraft) **bool { return &d.RRClient }},
	{input: "gtsm", label: "TTL security", kind: configmap.PeerSwitchTTLSecurity,
		model: func(s configmap.BGPSession) configmap.ModelValue { return s.GTSM },
		draft: func(d *configmap.PeerDraft) **bool { return &d.TTLSecurity }},
}

type adaptivePeerSwitch struct {
	Input    string
	Label    string
	On       bool
	Editable bool
	Origin   string

	spec adaptiveSwitchSpec
}

// adaptivePeerSwitchFields keeps a switch read-only wherever turning it on or off
// could not be told apart from what BIRD would inherit.
func adaptivePeerSwitchFields(peer configmap.BGPSession, staged configmap.PeerDraft, canSave bool) []adaptivePeerSwitch {
	fields := make([]adaptivePeerSwitch, 0, len(adaptiveSwitchSpecs))
	for _, spec := range adaptiveSwitchSpecs {
		value := spec.model(peer)
		field := adaptivePeerSwitch{Input: spec.input, Label: spec.label, spec: spec,
			On: value.Origin != 0 && value.Value == ""}
		refusal := adaptiveSwitchRefusal(peer, spec)
		inherited, templateStates := adaptiveInheritedSwitch(peer, spec.kind)
		switch {
		case refusal != "":
			field.Origin = refusal
		case value.Origin == configmap.OriginInherited:
			field.Origin = "Comes from template " + value.InheritedFrom + " (" + value.Span.String() +
				"); the peer cannot turn it off, because dropping a local statement would inherit it again."
		case value.Origin == configmap.OriginLocal && templateStates:
			field.Origin = "The template also states it (" + inherited.Span.String() +
				"). Removing the local statement would inherit it again, and the updater refuses that."
		case value.Origin == configmap.OriginLocal:
			field.Origin = "Stated in this peer block (" + value.Span.String() + "). Unticking removes the statement."
			field.Editable = canSave
		default:
			field.Origin = "The block states none, which is off. Ticking adds the statement."
			field.Editable = canSave
		}
		if held := *spec.draft(&staged); held != nil && field.Editable {
			field.On = *held
			field.Origin = "Staged in the pending draft; the file is unchanged until it is applied."
		}
		fields = append(fields, field)
	}
	return fields
}

// adaptiveSwitchRefusal reports why a session's switch is not written; empty means
// the switch is writable. A valued form or a block, an include or an unresolved
// template could set the switch beyond what the model reads, so a change there
// would be a guess.
func adaptiveSwitchRefusal(session configmap.BGPSession, spec adaptiveSwitchSpec) string {
	if session.InheritanceProblem != "" {
		return "The template inheritance is not resolved (" + session.InheritanceProblem +
			"), so birdy cannot tell what this switch would override."
	}
	for _, construct := range session.Unsupported {
		if construct.Keyword == "include" {
			return "An included file may set this switch, so birdy cannot tell what a change would override."
		}
	}
	local, inherited := 0, 0
	for _, statement := range session.SwitchStatements {
		if statement.Switch != spec.kind {
			continue
		}
		if statement.Shape != configmap.PeerSwitchBare {
			return "The switch is stated in a form birdy does not rewrite (" + statement.Text + "): " + statement.Reason()
		}
		if statement.Origin == configmap.OriginInherited {
			inherited++
			continue
		}
		local++
	}
	if local > 1 || inherited > 1 {
		return "The switch is set more than once in the block or its template, so birdy cannot tell which statement a change would rewrite."
	}
	return ""
}

// adaptiveInheritedSwitch is the template's statement that also states the
// switch. The updater refuses to turn such a local switch off, because removing
// the local statement would inherit the template's again.
func adaptiveInheritedSwitch(peer configmap.BGPSession, kind configmap.PeerSwitch) (configmap.PeerSwitchStatement, bool) {
	for _, statement := range peer.SwitchStatements {
		if statement.Switch == kind && statement.Origin == configmap.OriginInherited {
			return statement, true
		}
	}
	return configmap.PeerSwitchStatement{}, false
}

// adaptiveSwitchValues decodes the switch boxes from the posted body. The query is
// ignored so a link cannot turn a session option on, and a value other than the
// checkbox's own "1" refuses the form instead of reading as off, which keeps a
// malformed submission from staging a draft or an audit row.
func adaptiveSwitchValues(r *http.Request, errs map[string]string) (map[string]bool, bool) {
	switched := make(map[string]bool, len(adaptiveSwitchSpecs))
	valid := true
	for _, spec := range adaptiveSwitchSpecs {
		posted := r.PostForm[spec.input]
		switch {
		case len(posted) == 0:
		case len(posted) == 1 && posted[0] == "1":
			switched[spec.input] = true
		default:
			errs[spec.input] = "The switch input carries a value birdy does not write; nothing was saved."
			valid = false
		}
	}
	return switched, valid
}

// adaptivePeerSwitchChanges stages only a switch the page showed as editable and
// the form moved away from what it showed, so an untouched save never turns an
// inherited or absent switch into a local statement.
func adaptivePeerSwitchChanges(switched map[string]bool, switches []adaptivePeerSwitch, change *configmap.PeerDraft) {
	for _, field := range switches {
		if !field.Editable {
			continue
		}
		on := switched[field.Input]
		if on != field.On {
			*field.spec.draft(change) = &on
		}
	}
}

func adaptivePeerSwitchesUnchanged(change configmap.PeerDraft) bool {
	return change.Passive == nil && change.BFD == nil && change.RRClient == nil && change.TTLSecurity == nil
}

func adaptiveSwitchAudit(change configmap.PeerDraft) string {
	message := ""
	for _, spec := range adaptiveSwitchSpecs {
		if held := *spec.draft(&change); held != nil {
			state := " off"
			if *held {
				state = " on"
			}
			message += " " + spec.kind.Field() + state
		}
	}
	return message
}

// adaptiveNewPeerSwitch stages a switch for a new block only where the one selected
// template leaves it unambiguous. Unticked stays nil: a new block cannot turn off
// what its template sets, and a template that already turns it on needs no
// statement.
func adaptiveNewPeerSwitch(v *adaptivePeerNewView, spec adaptiveSwitchSpec) *bool {
	if !v.Switched[spec.input] {
		return nil
	}
	matches := adaptiveNewPeerTemplates(v)
	switch len(matches) {
	case 0:
		return nil
	case 1:
	default:
		v.Errs[spec.input] = "The config declares this template more than once, so birdy cannot tell what the switch would override."
		return nil
	}
	if refusal := adaptiveSwitchRefusal(matches[0], spec); refusal != "" {
		v.Errs[spec.input] = refusal
		return nil
	}
	if spec.model(matches[0]).Origin != 0 {
		return nil
	}
	on := true
	return &on
}

type adaptiveNewPeerSwitchRow struct {
	Input   string
	Label   string
	Checked bool
	Err     string
}

func (v adaptivePeerNewView) SwitchRows() []adaptiveNewPeerSwitchRow {
	rows := make([]adaptiveNewPeerSwitchRow, 0, len(adaptiveSwitchSpecs))
	for _, spec := range adaptiveSwitchSpecs {
		rows = append(rows, adaptiveNewPeerSwitchRow{
			Input: spec.input, Label: spec.label, Checked: v.Switched[spec.input], Err: v.Errs[spec.input],
		})
	}
	return rows
}
