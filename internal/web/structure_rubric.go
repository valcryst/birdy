package web

// Rubrics name the page an operator would look for a construct on. The
// inventory only reads them: no rubric implies an editable field.
const (
	rubricPeers      = "BGP peers"
	rubricStatic     = "Static routes"
	rubricRPKI       = "RPKI"
	rubricMonitoring = "BMP monitoring"
	rubricProtocols  = "Routing protocols"
	rubricTables     = "Tables"
	rubricFilters    = "Filters and functions"
	rubricSettings   = "Router settings"
	rubricOther      = "Other"
)

// structureRubricOrder fixes the row order, because the rubrics must not
// reshuffle with the size of the findings.
var structureRubricOrder = []string{
	rubricPeers, rubricStatic, rubricRPKI, rubricMonitoring,
	rubricProtocols, rubricTables, rubricFilters, rubricSettings, rubricOther,
}

// structureRubric assigns a finding by what the parser proved about it, never
// by its name. A kind birdy cannot place stays under Other instead of being
// guessed into a page.
func structureRubric(finding unmodeledStructure) string {
	switch finding.Category {
	case "protocol", "template":
		return protocolRubric(finding.Subtype)
	case "table":
		if finding.Subtype == "roa4" || finding.Subtype == "roa6" {
			return rubricRPKI
		}
		return rubricTables
	case "function", "filter":
		return rubricFilters
	case "cli", "log", "mrtdump", "persist", "scan time", "timeformat":
		return rubricSettings
	default:
		return rubricOther
	}
}

func protocolRubric(subtype string) string {
	switch subtype {
	case "bgp":
		return rubricPeers
	case "static":
		return rubricStatic
	case "rpki":
		return rubricRPKI
	case "bmp":
		return rubricMonitoring
	default:
		return rubricProtocols
	}
}
