package web

import (
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/valcryst/birdy-ng/internal/configmap"
)

type adaptivePeerTemplatesView struct {
	Active   string
	ReadOnly bool
	Err      string
	Rows     []adaptivePeerTemplateRow
}

type adaptivePeerTemplateRow struct {
	Name     string
	Parent   string
	Source   string
	Channels []configmap.Channel
	Peers    []adaptivePeerTemplateUse
	NewPeer  string
}

type adaptivePeerTemplateUse struct {
	Name string
	Href string
}

func (s *Server) handleAdaptivePeerTemplates(w http.ResponseWriter) {
	v := adaptivePeerTemplatesView{Active: "peers", ReadOnly: s.readOnly}
	source, err := s.readAdaptiveConfig()
	if err != nil {
		v.Err = err.Error()
	} else {
		v.Rows = adaptivePeerTemplateRows(configmap.ProjectConfig(source.parsed), s.configDir())
	}
	render(w, s.log, "adaptive_peer_templates.html", v)
}

func adaptivePeerTemplateRows(projection *configmap.Projection, configDir string) []adaptivePeerTemplateRow {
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
		span := template.Span
		if relative, err := filepath.Rel(configDir, span.File); err == nil {
			span.File = relative
		}
		rows = append(rows, adaptivePeerTemplateRow{
			Name: template.Name, Parent: template.Template, Source: span.String(),
			Channels: template.Channels, Peers: usage[template.Name],
			NewPeer: "/peers/new?template=" + url.QueryEscape(template.Name),
		})
	}
	return rows
}
