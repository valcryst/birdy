package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

var adaptiveNewPeerFamilies = []string{"ipv4", "ipv6"}

type adaptiveNewPeerFilterInput struct {
	Input   string
	Label   string
	Value   string
	Err     string
	Choices []adaptivePolicyChoice
	// EmptyLabel says what the empty choice does, which the selected template decides.
	EmptyLabel string
	// Custom keeps a posted value selectable that the config no longer offers.
	Custom bool
	// Inherited is set when the selected template supplies this direction and birdy can
	// override it; Locked when it supplies one birdy cannot rewrite.
	Inherited bool
	Locked    bool
	Template  string
}

type adaptiveNewPeerChannelInput struct {
	Family       string
	Filters      []adaptiveNewPeerFilterInput
	KeepFiltered bool
}

// adaptiveNewPeerTemplateState is what one template supplies per channel field, for
// the script that follows the template select.
type adaptiveNewPeerTemplateState struct {
	Inherit []string `json:"inherit"`
	Locked  []string `json:"locked"`
}

func (v adaptivePeerNewView) ChannelRows() []adaptiveNewPeerChannelInput {
	var rows []adaptiveNewPeerChannelInput
	templates := adaptiveNewPeerTemplates(v.templateSessions, v.Template)
	for _, family := range adaptiveNewPeerFamilies {
		row := adaptiveNewPeerChannelInput{Family: family, KeepFiltered: v.KeepFiltered[family]}
		for _, direction := range adaptiveFilterDirections {
			row.Filters = append(row.Filters, v.filterInput(templates, family, direction))
		}
		rows = append(rows, row)
	}
	return rows
}

// filterInput is one channel direction of the create form. The select offers what the
// config declares; a posted value nobody offers stays selectable, so a hand-built
// request is shown back instead of silently dropped by the next render.
func (v adaptivePeerNewView) filterInput(templates []configmap.BGPSession, family, direction string) adaptiveNewPeerFilterInput {
	input := family + "_" + direction
	value := v.Filters[input]
	choices := adaptivePolicyChoicesFor(v.PolicyChoices, family, direction)
	field := adaptiveNewPeerFilterInput{
		Input: input, Label: family + " " + direction, Value: value, Err: v.Errs[input],
		Choices:    choices,
		EmptyLabel: "BIRD's default",
		Custom: value != "" && !slices.ContainsFunc(choices, func(choice adaptivePolicyChoice) bool {
			return choice.Value == value
		}),
		Template: v.Template,
	}
	if len(templates) != 1 {
		return field
	}
	inherited, ok := adaptiveNewPeerTemplateField(templates[0], family, direction)
	if !ok {
		return field
	}
	switch {
	case !inherited.Editable:
		field.Locked = true
		field.EmptyLabel = "Set by the template"
	case inherited.Value != "":
		field.Inherited = true
		field.EmptyLabel = "Use template " + v.Template
	}
	return field
}

// adaptiveNewPeerTemplateStates classifies every template's channel fields once, so the
// form script can show inheritance for whichever template the operator picks.
func adaptiveNewPeerTemplateStates(templates []configmap.BGPSession) map[string]adaptiveNewPeerTemplateState {
	states := make(map[string]adaptiveNewPeerTemplateState, len(templates))
	for _, template := range templates {
		var state adaptiveNewPeerTemplateState
		for _, family := range adaptiveNewPeerFamilies {
			for _, direction := range adaptiveFilterDirections {
				field, ok := adaptiveNewPeerTemplateField(template, family, direction)
				input := family + "_" + direction
				switch {
				case !ok:
				case !field.Editable:
					state.Locked = append(state.Locked, input)
				case field.Value != "":
					state.Inherit = append(state.Inherit, input)
				}
			}
		}
		states[template.Name] = state
	}
	return states
}

// adaptiveNewPeerTemplateField is the channel direction one template supplies. A
// direction birdy cannot rewrite has Editable unset; a template without the family
// reports none at all, which the callers keep apart.
func adaptiveNewPeerTemplateField(template configmap.BGPSession, family, direction string) (adaptiveChannelFilterField, bool) {
	at := slices.IndexFunc(template.Channels, func(channel configmap.Channel) bool { return channel.Family == family })
	if at < 0 {
		return adaptiveChannelFilterField{}, false
	}
	channel := template.Channels[at]
	filter := channel.Import
	if direction == "export" {
		filter = channel.Export
	}
	field := adaptiveChannelFilterField{Family: family, Direction: direction}
	adaptiveChannelFilterValue(&field, channel, filter, nil, template.InheritanceProblem)
	return field, true
}

// sortedFilterNames lists the filters the config declares exactly once; a name
// declared twice cannot be referenced, so it is not offered.
func sortedFilterNames(markers map[string]configmap.FilterChannelMarker) []string {
	names := make([]string, 0, len(markers))
	for name := range markers {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// adaptiveNewPeerFilterInputs reads the four filter fields as chosen, so a refused
// save shows them again.
func adaptiveNewPeerFilterInputs(r *http.Request) map[string]string {
	inputs := make(map[string]string)
	for _, family := range adaptiveNewPeerFamilies {
		for _, direction := range adaptiveFilterDirections {
			input := family + "_" + direction
			inputs[input] = strings.TrimSpace(r.FormValue(input))
		}
	}
	return inputs
}

// adaptiveNewPeerLimitInputs reads the import limit fields as typed, so a refused save
// shows them again.
func adaptiveNewPeerLimitInputs(r *http.Request) map[string]string {
	limits := make(map[string]string, len(adaptiveNewPeerFamilies))
	for _, family := range adaptiveNewPeerFamilies {
		limits[family+"_import_limit"] = strings.TrimSpace(r.FormValue(family + "_import_limit"))
	}
	return limits
}

func adaptiveNewPeerKeepFiltered(r *http.Request) map[string]bool {
	values := make(map[string]bool, len(adaptiveNewPeerFamilies))
	for _, family := range adaptiveNewPeerFamilies {
		values[family] = r.FormValue(family+"_keep_filtered") == "1"
	}
	return values
}

// adaptiveNewPeerChannels builds the channel drafts of a new block. A channel option
// selects its channel even when the box is unticked, so a chosen value is never
// dropped silently. The writer decides whether the template allows the override.
func adaptiveNewPeerChannels(v *adaptivePeerNewView) []configmap.ChannelDraft {
	var drafts []configmap.ChannelDraft
	var selected []string
	for _, family := range adaptiveNewPeerFamilies {
		if !v.HasChannel(family) {
			continue
		}
		selected = append(selected, family)
		drafts = append(drafts, configmap.ChannelDraft{
			Family:             family,
			Import:             adaptiveNewPeerFilter(v, family, "import"),
			Export:             adaptiveNewPeerFilter(v, family, "export"),
			ImportLimit:        adaptiveNewPeerLimit(v, family),
			ImportKeepFiltered: v.KeepFiltered[family],
		})
	}
	v.Channels = selected
	return drafts
}

// adaptiveNewPeerFilter yields no override for an empty field or for the filter the
// template provably applies already; anything else is the writer's to accept. A filter
// whose body states another channel direction is refused before it reaches the writer.
func adaptiveNewPeerFilter(v *adaptivePeerNewView, family, direction string) *configmap.ChannelFilterRef {
	input := family + "_" + direction
	ref, problem := adaptiveChannelFilterDraft(adaptiveNewPeerTemplateFilter(v, family, direction), v.Filters[input])
	if problem == "" && ref != nil && ref.Mode == configmap.FilterNamed {
		problem = adaptiveFilterChannelProblem(v.policyMarkers[ref.Name], family, direction)
	}
	if problem != "" {
		v.Errs[input] = problem
	}
	return ref
}

// adaptiveNewPeerTemplateFilter is the filter text the selected template applies to
// a direction, or empty when it cannot be told for sure: an unresolved chain, a
// policy birdy cannot rewrite, a duplicated template or no statement at all.
func adaptiveNewPeerTemplateFilter(v *adaptivePeerNewView, family, direction string) string {
	templates := adaptiveNewPeerTemplates(v.templateSessions, v.Template)
	if len(templates) != 1 {
		return ""
	}
	field, ok := adaptiveNewPeerTemplateField(templates[0], family, direction)
	if !ok || !field.Editable {
		return ""
	}
	return field.Value
}

// adaptiveNewPeerLimit stages a typed import limit. It reads the same numbers as the edit
// form and refuses an override the template's own limit forbids: a limit with an action
// would lose it, because BIRD applies disable when an override names none. An empty
// field keeps what the template states, or leaves the channel without a limit.
func adaptiveNewPeerLimit(v *adaptivePeerNewView, family string) *int64 {
	input := family + "_import_limit"
	typed := v.Limits[input]
	if typed == "" {
		return nil
	}
	shown := ""
	if templates := adaptiveNewPeerTemplates(v.templateSessions, v.Template); len(templates) == 1 {
		if reason, _ := templates[0].ImportLimitProblem(family); reason != "" {
			v.Errs[input] = "The template's import limit cannot be overridden: " + reason + "."
			return nil
		}
		for _, channel := range templates[0].Channels {
			if channel.Family == family {
				shown = channel.ImportLimit.Value
			}
		}
	}
	limit, problem := adaptiveImportLimitDraft(shown, typed)
	if problem != "" {
		v.Errs[input] = problem
	}
	return limit
}
