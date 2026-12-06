package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

// maxImportLimit is the largest limit BIRD reads as a signed 32-bit number; zero
// is left out because BIRD treats a limit of 0 like "off", which the form never
// writes.
const maxImportLimit = 2147483647

const importLimitRangeProblem = "Enter an import limit between 1 and 2147483647 routes."

type adaptiveChannelLimitField struct {
	Family   string
	Input    string
	Value    string
	Origin   string
	Where    string
	Editable bool

	// Removable and Removed work as on adaptiveChannelFilterField.
	Removable   bool
	RemoveInput string
	Removed     bool
}

// adaptiveChannelLimitFields lists the import limit of each unicast channel. A
// limit stays read-only when a rewrite could change an action the page cannot
// show: one the config names, or one an include or an unresolved template may hold.
func adaptiveChannelLimitFields(peer configmap.BGPSession, staged []configmap.ChannelDraft, canSave bool) []adaptiveChannelLimitField {
	var fields []adaptiveChannelLimitField
	for _, channel := range peer.Channels {
		if channel.Family != "ipv4" && channel.Family != "ipv6" {
			continue
		}
		stagedChannel := stagedChannelDraft(staged, channel.Family)
		field := adaptiveChannelLimitField{
			Family: channel.Family, Input: channel.Family + "_import_limit",
			RemoveInput: channel.Family + "_import_limit_remove", Removed: stagedChannel.RemoveImportLimit,
		}
		adaptiveChannelLimitValue(&field, peer, channel, stagedChannel.ImportLimit)
		field.Editable = field.Editable && canSave
		field.Removable = field.Editable && channel.ImportLimit.Origin == configmap.OriginLocal
		fields = append(fields, field)
	}
	return fields
}

func adaptiveChannelLimitValue(field *adaptiveChannelLimitField, peer configmap.BGPSession, channel configmap.Channel, staged *int64) {
	limit := channel.ImportLimit
	if reason := adaptiveChannelLimitLock(peer, channel); reason != "" {
		field.Value = limit.Value
		field.Origin = "The import limit stays read-only: " + reason
		return
	}
	field.Editable = true
	switch {
	case field.Removed:
		field.Value = limit.Value
		field.Origin = "The pending draft removes the import limit statement of this channel; the template's limit or BIRD's default, no limit, then applies."
	case staged != nil:
		field.Value = strconv.FormatInt(*staged, 10)
		field.Origin = "Staged in the pending draft; the same number or an empty field keeps it. " + importLimitDefaultAction
	case limit.Origin == configmap.OriginLocal:
		field.Value = limit.Value
		field.Origin = importLimitDefaultAction
		field.Where = limit.Span.String()
	case limit.Origin == configmap.OriginInherited:
		field.Value = limit.Value
		field.Origin = "Comes from template " + limit.InheritedFrom + ". " + importLimitDefaultAction
		field.Where = limit.Span.String()
	default:
		field.Origin = "The channel states no import limit; a number typed here adds one. " + importLimitDefaultAction
	}
}

func adaptiveChannelLimitLock(peer configmap.BGPSession, channel configmap.Channel) string {
	if reason, _ := peer.ImportLimitProblem(channel.Family); reason != "" {
		return reason
	}
	if peer.InheritanceProblem != "" {
		return "the peer's template inheritance is not resolved (" + peer.InheritanceProblem + ")"
	}
	if channel.ImportPolicy.Issue == configmap.PolicyIssueIncluded {
		return channel.ImportPolicy.Construct.Reason
	}
	return ""
}

// adaptiveImportLimitDraft yields no change for an empty field or the number shown.
func adaptiveImportLimitDraft(shown, typed string) (*int64, string) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, ""
	}
	value, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || value < 1 || value > maxImportLimit {
		return nil, importLimitRangeProblem
	}
	if current, ok := importLimitNumber(shown); ok && current == value {
		return nil, ""
	}
	return &value, ""
}

// importLimitNumber reads a limit the way the config lexer does: decimal, or hex with a
// 0x prefix. The form input stays decimal, so this is the comparison side only.
func importLimitNumber(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	base := 10
	if len(text) > 2 && (strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X")) {
		text, base = text[2:], 16
	}
	value, err := strconv.ParseInt(text, base, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// adaptiveChannelLimitChanges adds the limits the form changed to the channel drafts.
// A disabled input posts nothing and is skipped here as well, so a hand-built request
// cannot rewrite a limit the page showed as read-only.
func adaptiveChannelLimitChanges(r *http.Request, v *adaptivePeerFormView, changes []configmap.ChannelDraft) ([]configmap.ChannelDraft, bool) {
	valid := true
	for _, field := range v.ChannelLimits {
		if !field.Editable || adaptiveChannelPostedOff(r, field.Family) {
			continue
		}
		limit, problem := adaptiveImportLimitDraft(field.Value, r.FormValue(field.Input))
		remove := field.Removable && r.FormValue(field.RemoveInput) != ""
		if remove && limit != nil {
			problem = removeOverrideConflict
		}
		if problem != "" {
			v.Errs[field.Input] = problem
			valid = false
		}
		if limit != nil || remove {
			var draft *configmap.ChannelDraft
			changes, draft = channelDraftFor(changes, field.Family)
			draft.ImportLimit, draft.RemoveImportLimit = limit, remove
		}
	}
	return changes, valid
}
