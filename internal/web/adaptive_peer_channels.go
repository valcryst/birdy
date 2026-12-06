package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

type adaptiveChannelFilterField struct {
	Family    string
	Direction string
	Input     string
	Value     string
	Origin    string
	Where     string
	Inherited string
	Editable  bool

	// ChannelOff marks an option whose family the peer's block leaves disabled.
	// The page greys the control out: a channel that does not exist has nowhere
	// for a draft to write the option.
	ChannelOff bool

	// Removable is set for an option the channel states itself, the only kind a
	// draft can delete; Removed shows a deletion the pending draft already holds.
	Removable   bool
	RemoveInput string
	Removed     bool
}

type adaptivePolicyChoice struct {
	Value  string
	Label  string
	Marker configmap.FilterChannelMarker
}

func adaptivePolicyChoices(names []string, markers map[string]configmap.FilterChannelMarker, pending configmap.Draft) []adaptivePolicyChoice {
	choices := []adaptivePolicyChoice{{Value: "all", Label: "all"}, {Value: "none", Label: "none"}}
	staged := stagedPolicies(pending)
	for _, name := range names {
		if staged[name].Kind != configmap.ChangeDelete {
			ref := configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: name}
			choices = append(choices, adaptivePolicyChoice{Value: ref.CanonicalText(), Label: name, Marker: markers[name]})
		}
	}
	return choices
}

func (field adaptiveChannelFilterField) CustomPolicyChoice(choices []adaptivePolicyChoice) bool {
	return field.Value != "" && !slices.ContainsFunc(choices, func(choice adaptivePolicyChoice) bool {
		return choice.Value == field.Value
	})
}

// Choices drops the filters a body marker puts in another channel direction, so the
// select never offers an assignment the updater refuses. A value the file already
// carries still shows up: CustomPolicyChoice adds it, whatever marker it states.
func (field adaptiveChannelFilterField) Choices(choices []adaptivePolicyChoice) []adaptivePolicyChoice {
	return adaptivePolicyChoicesFor(choices, field.Family, field.Direction)
}

func adaptivePolicyChoicesFor(choices []adaptivePolicyChoice, family, direction string) []adaptivePolicyChoice {
	out := make([]adaptivePolicyChoice, 0, len(choices))
	for _, choice := range choices {
		if choice.Marker.Fits(family, direction) {
			out = append(out, choice)
		}
	}
	return out
}

// adaptiveFilterChannelProblem names why a generated policy filter cannot be assigned
// to a channel direction, or "" when it can.
func adaptiveFilterChannelProblem(marker configmap.FilterChannelMarker, family, direction string) string {
	if marker.Fits(family, direction) {
		return ""
	}
	if marker.Family == "" || marker.Direction == "" {
		return "The filter's body marker names no channel direction birdy can read, so it cannot be assigned here."
	}
	return "The filter belongs to the " + marker.Family + " " + marker.Direction + " channel."
}

const removeOverrideConflict = "Remove the statement or enter a new value, not both."

var adaptiveFilterDirections = []string{"import", "export"}

// adaptiveChannelFilterFields lists the options in a locked state before it reads
// the staged draft, so a pending draft can never make a blocked option editable.
func adaptiveChannelFilterFields(peer configmap.BGPSession, staged []configmap.ChannelDraft, canSave bool) []adaptiveChannelFilterField {
	var fields []adaptiveChannelFilterField
	channels := append([]configmap.Channel(nil), peer.Channels...)
	for _, family := range adaptiveNewPeerFamilies {
		if !slices.ContainsFunc(channels, func(channel configmap.Channel) bool { return channel.Family == family }) {
			channels = append(channels, configmap.Channel{Family: family})
		}
	}
	for _, channel := range channels {
		if channel.Family != "ipv4" && channel.Family != "ipv6" {
			continue
		}
		stagedChannel := stagedChannelDraft(staged, channel.Family)
		off := !adaptiveChannelPresent(peer.Channels, channel.Family, stagedChannel)
		for _, direction := range adaptiveFilterDirections {
			filter, stagedRef, stagedRemoved := channel.Import, stagedChannel.Import, stagedChannel.RemoveImport
			if direction == "export" {
				filter, stagedRef, stagedRemoved = channel.Export, stagedChannel.Export, stagedChannel.RemoveExport
			}
			field := adaptiveChannelFilterField{
				Family: channel.Family, Direction: direction, Input: channel.Family + "_" + direction,
				RemoveInput: channel.Family + "_" + direction + "_remove", Removed: stagedRemoved, ChannelOff: off,
			}
			adaptiveChannelFilterValue(&field, channel, filter, stagedRef, peer.InheritanceProblem)
			if off {
				field.Origin = "The " + channel.Family + " channel is disabled, so this option applies nowhere. Enable the channel to set it."
			}
			if stagedRef == nil && !stagedRemoved {
				field.Inherited = filter.InheritedFrom
				if field.Inherited == "" {
					field.Inherited = channel.PolicyBlockFor(direction).Construct.InheritedFrom
				}
			}
			field.Editable = field.Editable && canSave && !off
			field.Removable = field.Editable && filter.Origin == configmap.OriginLocal
			fields = append(fields, field)
		}
	}
	return fields
}

// adaptiveChannelPolicyGroup pairs the two directions of one channel, so the form can
// show import and export beside each other.
type adaptiveChannelPolicyGroup struct {
	Family string
	Fields []adaptiveChannelFilterField
}

func (v adaptivePeerFormView) ChannelPolicyGroups() []adaptiveChannelPolicyGroup {
	var groups []adaptiveChannelPolicyGroup
	for _, field := range v.ChannelFilters {
		if len(groups) == 0 || groups[len(groups)-1].Family != field.Family {
			groups = append(groups, adaptiveChannelPolicyGroup{Family: field.Family})
		}
		groups[len(groups)-1].Fields = append(groups[len(groups)-1].Fields, field)
	}
	return groups
}

// adaptiveChannelPresent is the channel state the form shows: the files' channel
// unless the pending draft switches it on or off.
func adaptiveChannelPresent(channels []configmap.Channel, family string, staged configmap.ChannelDraft) bool {
	if staged.Present != nil {
		return *staged.Present
	}
	return slices.ContainsFunc(channels, func(channel configmap.Channel) bool { return channel.Family == family })
}

func stagedChannelDraft(staged []configmap.ChannelDraft, family string) configmap.ChannelDraft {
	at := slices.IndexFunc(staged, func(draft configmap.ChannelDraft) bool { return draft.Family == family })
	if at < 0 {
		return configmap.ChannelDraft{}
	}
	return staged[at]
}

func adaptiveChannelFilterValue(field *adaptiveChannelFilterField, channel configmap.Channel, filter configmap.ChannelFilter, staged *configmap.ChannelFilterRef, inheritanceProblem string) {
	policy := channel.PolicyBlockFor(field.Direction)
	filesText := configmap.ChannelFilterRef{Mode: filter.Mode, Name: filter.Name}.CanonicalText()
	switch {
	case inheritanceProblem != "":
		field.Value = filesText
		field.Origin = "The peer's template inheritance is not resolved (" + inheritanceProblem +
			"), so the " + field.Direction + " option stays read-only."
		return
	case policy.Issue != configmap.PolicyIssueNone:
		field.Value = policy.Construct.Text
		field.Origin = policy.Construct.Reason
		field.Where = policy.Construct.Span.String()
		return
	}
	if field.Removed {
		field.Value = filesText
		field.Origin = "Pending removal. The template or BIRD default will apply."
		field.Editable = true
		return
	}
	if staged != nil {
		field.Value = staged.CanonicalText()
		field.Origin = "Pending change."
		field.Editable = true
		return
	}
	switch filter.Origin {
	case configmap.OriginLocal:
		field.Value = filesText
		field.Where = filter.Span.String()
	case configmap.OriginInherited:
		field.Value = filesText
		field.Origin = "Comes from template " + filter.InheritedFrom + "."
		field.Where = filter.Span.String()
	}
	field.Editable = true
}

// An empty field and the shown value yield no draft: saving an inherited filter
// must not turn it into a local override. Whether a filter name exists is left to
// the updater, which resolves it against the config.
func adaptiveChannelFilterDraft(shown, typed string) (*configmap.ChannelFilterRef, string) {
	words := strings.Fields(typed)
	if len(words) == 0 || strings.Join(words, " ") == shown {
		return nil, ""
	}
	switch {
	case len(words) == 1 && words[0] == "all":
		return &configmap.ChannelFilterRef{Mode: configmap.FilterAll}, ""
	case len(words) == 1 && words[0] == "none":
		return &configmap.ChannelFilterRef{Mode: configmap.FilterNone}, ""
	case len(words) == 2 && words[0] == "filter":
		return &configmap.ChannelFilterRef{Mode: configmap.FilterNamed, Name: words[1]}, ""
	}
	return nil, "Use all, none or filter NAME."
}

// A disabled input posts nothing and is skipped here anyway, so a hand-built request
// cannot rewrite an option the page showed as read-only.
func adaptiveChannelFilterChanges(r *http.Request, v *adaptivePeerFormView) ([]configmap.ChannelDraft, bool) {
	var changes []configmap.ChannelDraft
	valid := true
	for _, field := range v.ChannelFilters {
		if !field.Editable || adaptiveChannelPostedOff(r, field.Family) {
			continue
		}
		ref, problem := adaptiveChannelFilterDraft(field.Value, r.FormValue(field.Input))
		remove := field.Removable && r.FormValue(field.RemoveInput) != ""
		if remove && ref != nil {
			problem = removeOverrideConflict
		}
		if problem == "" && ref != nil && ref.Mode == configmap.FilterNamed {
			problem = adaptiveFilterChannelProblem(v.policyMarkers[ref.Name], field.Family, field.Direction)
		}
		if problem != "" {
			v.Errs[field.Input] = problem
			valid = false
		}
		if ref != nil || remove {
			changes = addChannelFilterDraft(changes, field, ref, remove)
		}
	}
	return changes, valid
}

func addChannelFilterDraft(changes []configmap.ChannelDraft, field adaptiveChannelFilterField, ref *configmap.ChannelFilterRef, remove bool) []configmap.ChannelDraft {
	changes, draft := channelDraftFor(changes, field.Family)
	if field.Direction == "import" {
		draft.Import, draft.RemoveImport = ref, remove
	} else {
		draft.Export, draft.RemoveExport = ref, remove
	}
	return changes
}

// channelDraftFor returns the draft of one family, appended when changes has none.
// The pointer is valid until the next append to changes.
func channelDraftFor(changes []configmap.ChannelDraft, family string) ([]configmap.ChannelDraft, *configmap.ChannelDraft) {
	at := slices.IndexFunc(changes, func(draft configmap.ChannelDraft) bool { return draft.Family == family })
	if at < 0 {
		changes = append(changes, configmap.ChannelDraft{Family: family})
		at = len(changes) - 1
	}
	return changes, &changes[at]
}

// Filter names are not secrets, so the audit row says which option was staged.
func adaptiveChannelAudit(drafts []configmap.ChannelDraft) string {
	var message string
	for _, draft := range drafts {
		if draft.Present != nil && !*draft.Present {
			message += " " + draft.Family + " disabled"
			continue
		}
		if draft.Present != nil {
			message += " " + draft.Family + " enabled"
		}
		for _, option := range []struct {
			direction string
			ref       *configmap.ChannelFilterRef
			removed   bool
		}{{"import", draft.Import, draft.RemoveImport}, {"export", draft.Export, draft.RemoveExport}} {
			if option.ref != nil {
				message += " " + draft.Family + " " + option.direction + " " + option.ref.CanonicalText()
			}
			if option.removed {
				message += " " + draft.Family + " " + option.direction + " removed"
			}
		}
		if draft.ImportLimit != nil {
			message += fmt.Sprintf(" %s import limit %d", draft.Family, *draft.ImportLimit)
		}
		if draft.RemoveImportLimit {
			message += " " + draft.Family + " import limit removed"
		}
	}
	return message
}
