package web

import (
	"slices"

	"github.com/floreabogdan/birdy/internal/configmap"
)

type adaptivePolicyPeerUse struct {
	Name   string
	Href   string
	Staged bool
}

// Only a resolved effective statement proves that a peer uses the filter.
func adaptivePolicyUsers(projection *configmap.Projection, pending configmap.Draft, directions ...string) map[string][]adaptivePolicyPeerUse {
	users := make(map[string][]adaptivePolicyPeerUse)
	staged := stagedPeerDrafts(pending)
	templates := make(map[string][]configmap.BGPSession)
	for _, template := range projection.PeerTemplates {
		templates[template.Name] = append(templates[template.Name], template)
	}
	for _, peer := range projection.Peers {
		draft := staged[peer.Name]
		if peer.InheritanceProblem != "" || draft.Kind == configmap.ChangeDelete {
			continue
		}
		for _, direction := range directions {
			addPolicyUsers(users, peer, templates[peer.Template], draft, direction)
		}
	}
	return users
}

func addPolicyUsers(users map[string][]adaptivePolicyPeerUse, peer configmap.BGPSession, templates []configmap.BGPSession,
	draft configmap.PeerDraft, direction string) {
	for _, channel := range peer.Channels {
		name := namedChannelPolicy(channel, direction)
		effective := name
		if draft.Kind == configmap.ChangeUpdate && channel.PolicyBlockFor(direction).Issue == configmap.PolicyIssueNone {
			effective = stagedChannelPolicy(channel, stagedChannelDraft(draft.Channels, channel.Family), templates, direction)
		}
		if effective != "" {
			use := adaptivePolicyPeerUse{Name: peer.Name, Href: adaptiveConfigHref(peer.Name) + "#policies", Staged: effective != name}
			users[effective] = appendPolicyPeerUse(users[effective], use)
		}
	}
}

func stagedChannelPolicy(channel configmap.Channel, draft configmap.ChannelDraft, templates []configmap.BGPSession, direction string) string {
	ref, removed := draft.Import, draft.RemoveImport
	if direction == "export" {
		ref, removed = draft.Export, draft.RemoveExport
	}
	if removed {
		if len(templates) == 1 {
			for _, inherited := range templates[0].Channels {
				if inherited.Family == channel.Family {
					return namedChannelPolicy(inherited, direction)
				}
			}
		}
		return ""
	}
	if ref != nil {
		if ref.Mode == configmap.FilterNamed {
			return ref.Name
		}
		return ""
	}
	return namedChannelPolicy(channel, direction)
}

func namedChannelPolicy(channel configmap.Channel, direction string) string {
	if channel.PolicyBlockFor(direction).Issue != configmap.PolicyIssueNone {
		return ""
	}
	filter := channel.Import
	if direction == "export" {
		filter = channel.Export
	}
	if filter.Mode == configmap.FilterNamed {
		return filter.Name
	}
	return ""
}

func appendPolicyPeerUse(uses []adaptivePolicyPeerUse, use adaptivePolicyPeerUse) []adaptivePolicyPeerUse {
	for at := range uses {
		if uses[at].Name == use.Name {
			uses[at].Staged = uses[at].Staged || use.Staged
			return uses
		}
	}
	return append(uses, use)
}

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
