package web

import (
	"net/http"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

type adaptivePeerTemplatesView struct {
	Active    string
	ReadOnly  bool
	Err       string
	Flash     string
	DraftView string
	Rows      []adaptivePeerTemplateRow
}

type adaptivePeerTemplateRow struct {
	Name     string
	Parent   string
	Channels []configmap.Channel
	Peers    []adaptivePeerTemplateUse
}

type adaptivePeerTemplateUse struct {
	Name string
	Href string
}

func (s *Server) handleAdaptivePeerTemplates(w http.ResponseWriter, r *http.Request) {
	v := adaptivePeerTemplatesView{Active: "peers/templates", ReadOnly: s.readOnly, Flash: s.flashMsg(w, r)}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
	} else {
		v.Rows = adaptivePeerTemplateRows(configmap.ProjectConfig(source.parsed))
		held, err := s.readAdaptiveObjectDraft(source)
		if err != nil {
			v.Err = err.Error()
		} else {
			v.DraftView = held.Status.ViewToken
		}
	}
	render(w, s.log, "adaptive_peer_templates.html", v)
}

func adaptivePeerTemplateRows(projection *configmap.Projection) []adaptivePeerTemplateRow {
	usage := make(map[string][]adaptivePeerTemplateUse)
	for _, peer := range projection.Peers {
		if peer.Template != "" {
			usage[peer.Template] = append(usage[peer.Template], adaptivePeerTemplateUse{
				Name: peer.Name, Href: adaptiveConfigHref(peer.Name),
			})
		}
	}
	rows := make([]adaptivePeerTemplateRow, 0, len(projection.PeerTemplates))
	for _, template := range projection.PeerTemplates {
		rows = append(rows, adaptivePeerTemplateRow{
			Name: template.Name, Parent: template.Template,
			Channels: template.Channels, Peers: usage[template.Name],
		})
	}
	return rows
}
