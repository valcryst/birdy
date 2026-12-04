package web

import (
	"github.com/floreabogdan/birdy/internal/configmap"
)

// importLimitDefaultAction is shown beside every plain import limit: the config
// states no action, and BIRD then disables the protocol when the limit is hit.
const importLimitDefaultAction = "Exceeding it disables the protocol: the statement names no action, so BIRD's default action, disable, applies."

// adaptiveChannelOptions is everything one channel block states, read-only. The
// edit fields above cover only the options birdy can write.
type adaptiveChannelOptions struct {
	Family      string
	Where       string
	Fields      []adaptiveField
	Unsupported []adaptiveConstruct
}

// adaptiveChannelOptionsOf keeps an option birdy does not model in Unsupported as
// written, so the page never shows a value it cannot stand behind.
func adaptiveChannelOptionsOf(peer configmap.BGPSession) []adaptiveChannelOptions {
	out := make([]adaptiveChannelOptions, 0, len(peer.Channels))
	for _, channel := range peer.Channels {
		options := adaptiveChannelOptions{
			Family:      channel.Family,
			Where:       channel.Span.String(),
			Unsupported: adaptiveConstructsOf(channel.Unsupported),
		}
		for _, option := range []struct {
			label string
			value configmap.ModelValue
		}{
			{"Table", channel.Table},
			{"Import", adaptiveFilterValue(channel.Import)},
			{"Export", adaptiveFilterValue(channel.Export)},
			{"Import limit", channel.ImportLimit},
			{"Next hop", channel.NextHop},
		} {
			if option.value.Origin == 0 {
				continue
			}
			field := adaptiveFieldOf(option.label, option.value, false)
			if option.label == "Import limit" && option.value.Origin != configmap.OriginUnsupported {
				field.Reason = importLimitDefaultAction
			}
			options.Fields = append(options.Fields, field)
		}
		out = append(out, options)
	}
	return out
}

// adaptiveFilterValue shows a named or all/none filter as a value. An inline
// filter is left to the Unsupported list, which carries its text.
func adaptiveFilterValue(filter configmap.ChannelFilter) configmap.ModelValue {
	if filter.Mode == configmap.FilterUnset || filter.Mode == configmap.FilterInline {
		return configmap.ModelValue{}
	}
	return configmap.ModelValue{
		Value:         configmap.ChannelFilterRef{Mode: filter.Mode, Name: filter.Name}.CanonicalText(),
		Origin:        filter.Origin,
		Span:          filter.Span,
		InheritedFrom: filter.InheritedFrom,
	}
}
