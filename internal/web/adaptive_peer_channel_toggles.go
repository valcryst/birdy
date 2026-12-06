package web

import (
	"net/http"
	"slices"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

type adaptiveChannelToggle struct {
	Family    string
	Present   bool
	Inherited string
	Locked    bool
}

func adaptiveChannelToggles(peer configmap.BGPSession, templates []configmap.BGPSession, staged configmap.PeerDraft) []adaptiveChannelToggle {
	var inherited []configmap.Channel
	if at := slices.IndexFunc(templates, func(t configmap.BGPSession) bool { return t.Name == peer.Template }); at >= 0 {
		inherited = templates[at].Channels
	}
	var rows []adaptiveChannelToggle
	for _, family := range adaptiveNewPeerFamilies {
		isFamily := func(channel configmap.Channel) bool { return channel.Family == family }
		row := adaptiveChannelToggle{Family: family, Present: slices.ContainsFunc(peer.Channels, isFamily), Locked: peer.InheritanceProblem != ""}
		if slices.ContainsFunc(inherited, isFamily) {
			row.Inherited = peer.Template
		} else if present := stagedChannelDraft(staged.Channels, family).Present; present != nil {
			row.Present = *present
		}
		rows = append(rows, row)
	}
	return rows
}

func adaptiveChannelPostedOff(r *http.Request, family string) bool {
	return r.PostFormValue("channel_"+family) == "off"
}

func adaptiveChannelToggleChanges(r *http.Request, rows []adaptiveChannelToggle, changes []configmap.ChannelDraft) []configmap.ChannelDraft {
	for _, row := range rows {
		value := r.PostFormValue("channel_" + row.Family)
		if row.Locked || row.Inherited != "" || (value != "on" && value != "off") || (value == "on") == row.Present {
			continue
		}
		present := value == "on"
		var draft *configmap.ChannelDraft
		changes, draft = channelDraftFor(changes, row.Family)
		draft.Present = &present
	}
	return changes
}
