package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

var adaptiveNewPeerFamilies = []string{"ipv4", "ipv6"}

type adaptiveNewPeerFilterInput struct {
	Input string
	Label string
	Value string
	Err   string
}

type adaptiveNewPeerChannelInput struct {
	Family       string
	Filters      []adaptiveNewPeerFilterInput
	KeepFiltered bool
}

func (v adaptivePeerNewView) ChannelRows() []adaptiveNewPeerChannelInput {
	var rows []adaptiveNewPeerChannelInput
	for _, family := range adaptiveNewPeerFamilies {
		row := adaptiveNewPeerChannelInput{Family: family, KeepFiltered: v.KeepFiltered[family]}
		for _, direction := range adaptiveFilterDirections {
			input := family + "_" + direction
			row.Filters = append(row.Filters, adaptiveNewPeerFilterInput{
				Input: input, Label: family + " " + direction, Value: v.Filters[input], Err: v.Errs[input],
			})
		}
		rows = append(rows, row)
	}
	return rows
}

// adaptiveNewPeerFilterInputs reads the four filter fields as typed, so a refused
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

func adaptiveNewPeerKeepFiltered(r *http.Request) map[string]bool {
	values := make(map[string]bool, len(adaptiveNewPeerFamilies))
	for _, family := range adaptiveNewPeerFamilies {
		values[family] = r.FormValue(family+"_keep_filtered") == "1"
	}
	return values
}

// adaptiveNewPeerChannels builds the channel drafts of a new block. A filled filter
// field selects its channel even when the box is unticked, so a typed value is never
// dropped silently. The writer decides whether the template allows the override.
func adaptiveNewPeerChannels(v *adaptivePeerNewView) []configmap.ChannelDraft {
	var drafts []configmap.ChannelDraft
	var selected []string
	for _, family := range adaptiveNewPeerFamilies {
		typedImport := v.Filters[family+"_import"]
		typedExport := v.Filters[family+"_export"]
		if !v.HasChannel(family) && typedImport == "" && typedExport == "" && !v.KeepFiltered[family] {
			continue
		}
		selected = append(selected, family)
		drafts = append(drafts, configmap.ChannelDraft{
			Family:             family,
			Import:             adaptiveNewPeerFilter(v, family, "import"),
			Export:             adaptiveNewPeerFilter(v, family, "export"),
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
	templates := adaptiveNewPeerTemplates(v)
	if len(templates) != 1 {
		return ""
	}
	template := templates[0]
	at := slices.IndexFunc(template.Channels, func(channel configmap.Channel) bool { return channel.Family == family })
	if at < 0 {
		return ""
	}
	channel := template.Channels[at]
	filter := channel.Import
	if direction == "export" {
		filter = channel.Export
	}
	field := adaptiveChannelFilterField{Family: family, Direction: direction}
	adaptiveChannelFilterValue(&field, channel, filter, nil, template.InheritanceProblem)
	if !field.Editable {
		return ""
	}
	return field.Value
}
