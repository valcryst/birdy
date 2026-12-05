package configmap

import (
	"strings"

	"github.com/floreabogdan/birdy/internal/birdcfg"
)

const filterChannelMarkerPrefix = "# birdy-channel: "

// FilterChannelComment pins a generated filter to one channel without relying on its name.
func FilterChannelComment(family, direction string) string {
	return filterChannelMarkerPrefix + family + " " + direction
}

// FilterChannelMarker is the channel direction a generated policy filter states for
// itself. The statement lives in the body, so an assignment never reads a channel out
// of a filter name: a name is free text an operator picked.
type FilterChannelMarker struct {
	// Family is "ipv4" or "ipv6", Direction "import" or "export". Both are empty when
	// the body states the marker without a channel birdy can read.
	Family    string
	Direction string
	// Stated reports whether the body carries the marker. A hand-written filter
	// states none and stays assignable to every channel.
	Stated bool
}

// Fits reports whether the marker leaves the filter assignable to a channel
// direction. A filter that states no marker fits all of them.
func (m FilterChannelMarker) Fits(family, direction string) bool {
	return !m.Stated || (m.Family == family && m.Direction == direction)
}

// FilterChannelMarkers reads the marker of every filter the config declares, keyed by
// symbol. A name declared more than once is left out: a draft cannot reference it,
// see PeerFilterNames.
func FilterChannelMarkers(parsed *birdcfg.ParsedConfig) map[string]FilterChannelMarker {
	index, err := newConfigIndex(parsed)
	if err != nil {
		return nil
	}
	markers := make(map[string]FilterChannelMarker, len(index.decls))
	for key, refs := range index.decls {
		if key.kind != declareFilter || len(refs) != 1 {
			continue
		}
		markers[key.name] = filterChannelMarker(refs[0])
	}
	return markers
}

// filterChannelMarker reads the marker from the first line of the body that carries
// text. A body whose first text is anything else states none, so a comment deeper in
// the body cannot claim a channel.
func filterChannelMarker(ref blockRef) FilterChannelMarker {
	for _, line := range strings.Split(filterBodyText(ref.source(), ref.node), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return parseFilterChannelMarker(line)
		}
	}
	return FilterChannelMarker{}
}

func parseFilterChannelMarker(line string) FilterChannelMarker {
	rest, ok := strings.CutPrefix(line, filterChannelMarkerPrefix)
	if !ok {
		return FilterChannelMarker{}
	}
	words := strings.Fields(rest)
	if len(words) != 2 || !channelFamily(words[0]) || !filterDirection(words[1]) {
		return FilterChannelMarker{Stated: true}
	}
	return FilterChannelMarker{Family: words[0], Direction: words[1], Stated: true}
}

// filterChannelRefusal names why a channel direction may not reference the filter,
// or "" when it may. The marker decides, never the filter's name.
func filterChannelRefusal(marker FilterChannelMarker, family, direction string) string {
	switch {
	case marker.Fits(family, direction):
		return ""
	case marker.Family == "" || marker.Direction == "":
		return reasonFilterMarker
	}
	return reasonFilterChannel
}

// channelFamily reports whether the word names a unicast channel birdy writes.
func channelFamily(family string) bool {
	return family == "ipv4" || family == "ipv6"
}

// filterDirection reports whether the word names one direction of a channel.
func filterDirection(direction string) bool {
	return direction == "import" || direction == "export"
}
