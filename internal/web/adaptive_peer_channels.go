package web

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/floreabogdan/birdy/internal/configmap"
)

type adaptiveChannelFilterField struct {
	Family    string
	Direction string
	Input     string
	Value     string
	Origin    string
	Editable  bool

	// Removable is set for an option the channel states itself, the only kind a
	// draft can delete; Removed shows a deletion the pending draft already holds.
	Removable   bool
	RemoveInput string
	Removed     bool
}

const removeOverrideConflict = "Remove the statement or enter a new value, not both."

var adaptiveFilterDirections = []string{"import", "export"}

// adaptiveChannelFilterFields lists the options in a locked state before it reads
// the staged draft, so a pending draft can never make a blocked option editable.
func adaptiveChannelFilterFields(peer configmap.BGPSession, staged []configmap.ChannelDraft, canSave bool) []adaptiveChannelFilterField {
	var fields []adaptiveChannelFilterField
	for _, channel := range peer.Channels {
		if channel.Family != "ipv4" && channel.Family != "ipv6" {
			continue
		}
		stagedChannel := stagedChannelDraft(staged, channel.Family)
		for _, direction := range adaptiveFilterDirections {
			filter, stagedRef, stagedRemoved := channel.Import, stagedChannel.Import, stagedChannel.RemoveImport
			if direction == "export" {
				filter, stagedRef, stagedRemoved = channel.Export, stagedChannel.Export, stagedChannel.RemoveExport
			}
			field := adaptiveChannelFilterField{
				Family: channel.Family, Direction: direction, Input: channel.Family + "_" + direction,
				RemoveInput: channel.Family + "_" + direction + "_remove", Removed: stagedRemoved,
			}
			adaptiveChannelFilterValue(&field, channel, filter, stagedRef, peer.InheritanceProblem)
			field.Editable = field.Editable && canSave
			field.Removable = field.Editable && filter.Origin == configmap.OriginLocal
			fields = append(fields, field)
		}
	}
	return fields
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
		field.Origin = "The " + field.Direction + " option is one birdy cannot rewrite: " + policy.Construct.Reason
		return
	}
	if field.Removed {
		field.Value = filesText
		field.Origin = "The pending draft removes the " + field.Direction + " statement of this channel; the template's value or BIRD's default then applies."
		field.Editable = true
		return
	}
	if staged != nil {
		field.Value = staged.CanonicalText()
		field.Origin = "Staged in the pending draft; the same value or an empty field changes nothing."
		field.Editable = true
		return
	}
	switch filter.Origin {
	case configmap.OriginLocal:
		field.Value = filesText
		field.Origin = "Stated in this channel (" + filter.Span.String() + "). An empty field keeps it."
	case configmap.OriginInherited:
		field.Value = filesText
		field.Origin = "Comes from template " + filter.InheritedFrom + " (" + filter.Span.String() +
			"); a value typed here overrides it, an empty field keeps the inherited one."
	default:
		field.Origin = "The channel states no " + field.Direction + " option; a value typed here adds one."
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
		if !field.Editable {
			continue
		}
		ref, problem := adaptiveChannelFilterDraft(field.Value, r.FormValue(field.Input))
		remove := field.Removable && r.FormValue(field.RemoveInput) != ""
		if remove && ref != nil {
			problem = removeOverrideConflict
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
