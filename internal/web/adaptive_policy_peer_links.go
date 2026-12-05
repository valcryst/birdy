package web

import (
	"slices"

	"github.com/floreabogdan/birdy/internal/configmap"
)

type adaptivePolicyPeerLink struct {
	Name string
	Href string
}

func adaptivePolicyPeerLinks(peers []configmap.BGPSession, pending configmap.Draft) []adaptivePolicyPeerLink {
	staged := stagedPeerDrafts(pending)
	var links []adaptivePolicyPeerLink
	for _, peer := range peers {
		change := staged[peer.Name]
		if change.Kind == configmap.ChangeDelete {
			continue
		}
		fields := adaptiveChannelFilterFields(peer, change.Channels, true)
		if slices.ContainsFunc(fields, func(field adaptiveChannelFilterField) bool { return field.Editable }) {
			links = append(links, adaptivePolicyPeerLink{Name: peer.Name, Href: adaptiveConfigHref(peer.Name) + "#policies"})
		}
	}
	return links
}
