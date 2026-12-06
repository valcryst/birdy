package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/valcryst/birdy-ng/internal/birdc"
	"github.com/valcryst/birdy-ng/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*.css static/*.js static/fonts/*.woff2 static/brand/*.svg
var staticFS embed.FS

type configDetailsView struct {
	ID, Label, Where, Note string
}

var funcs = template.FuncMap{
	"configDetails": func(id, label, where, note string) configDetailsView {
		return configDetailsView{ID: "config-details-" + id, Label: label, Where: where, Note: note}
	},
	"remoteView": isRemoteView,
	// remoteLink asks per destination, so a shared menu group cannot keep offering
	// a link the remote guard would refuse.
	"remoteLink": func(v any, path string) bool {
		return !isRemoteView(v) || remoteLinkServed(path)
	},
	// navGroup is the sidebar group a page names as active. A page that sits on a
	// sub-item names it after a slash, so the group stays tinted either way.
	"navGroup": func(active string) string {
		group, _, _ := strings.Cut(active, "/")
		return group
	},
	// subnavCurrent marks the sidebar sub-item the page is on. Keys are the same
	// "group/item" values pages carry in Active.
	"subnavCurrent": func(active, key string) template.HTMLAttr {
		if active != key {
			return ""
		}
		return template.HTMLAttr(` class="active" aria-current="page"`)
	},
	// libraryNav bundles the tab and the page's view: a template invocation takes
	// one argument, and every tab has to be gated by the view it renders.
	"libraryNav": func(v any, tab string) libraryNavView {
		return libraryNavView{View: v, Tab: tab}
	},
	// eventTable renders the activity table the dashboard and the timeline share.
	// bodyID names the tbody a poll rewrites in place; the timeline passes "".
	"eventTable": func(bodyID string, events []store.Event) eventTableView {
		return eventTableView{BodyID: bodyID, Events: events}
	},
	"since": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return time.Since(t).Round(time.Second).String()
	},
	"fmttime": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"fmteventtime": func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.UTC().Format("2006-01-02 15:04:05")
	},
	// isotime feeds data-ts attributes so the client can render
	// relative times ("2m ago") that stay correct without reloads.
	"isotime": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	},
	"eventBadge": func(kind string) template.HTML {
		class, label := eventBadgeParts(kind)
		return template.HTML(`<span class="badge ` + class + `">` + template.HTMLEscapeString(label) + `</span>`)
	},
	"sessionBadge": func(up bool, state string) template.HTML {
		class := "badge-danger"
		if up {
			class = "badge-success"
		}
		return template.HTML(`<span class="badge ` + class + `"><span class="dot"></span>` + template.HTMLEscapeString(state) + `</span>`)
	},
	// versionBadge renders a config version's outcome.
	"versionBadge": func(status string) template.HTML {
		class, label := "badge", status
		switch status {
		case store.ConfigConfirmed:
			class, label = "badge-success", "confirmed"
		case store.ConfigPending:
			class, label = "badge-warning", "pending"
		case store.ConfigReverted:
			class, label = "badge", "reverted"
		case store.ConfigFailed:
			class, label = "badge-danger", "failed"
		}
		return template.HTML(`<span class="badge ` + class + `">` + template.HTMLEscapeString(label) + `</span>`)
	},
	// shortsha abbreviates a config hash for a compact history row.
	"shortsha": func(sha string) string {
		if len(sha) > 12 {
			return sha[:12]
		}
		return sha
	},
	"progressClass": func(pct float64) string {
		switch {
		case pct >= 90:
			return "p-danger"
		case pct >= 70:
			return "p-warning"
		default:
			return ""
		}
	},
	// importLimitPct returns -1 when no numeric limit is configured (e.g. the
	// channel has no import limit set), so the template can hide the bar.
	"importLimitPct": func(imported int, limitStr string) float64 {
		limit, _ := birdc.ParseImportLimit(limitStr)
		if limit <= 0 {
			return -1
		}
		pct := float64(imported) / float64(limit) * 100
		if pct > 100 {
			pct = 100
		}
		return pct
	},
	// comma groups thousands: a router carries millions of routes and
	// "2600141" is unreadable at a glance. Mirrored by comma() in dashboard.js.
	// Takes ints and the bare numeric strings BIRD hands back (import limits).
	"comma": commaVal,
	// ratio drives the gauge bars on the stat cards. Templates cannot divide.
	"ratio": ratio,
	// has reports membership in an id list, for pre-selecting multi-selects.
	"has": func(ids []int64, id int64) bool { return slices.Contains(ids, id) },
	// sparkline draws a route-count history series as an inline SVG line.
	"sparkline": sparklineHTML,
	// fieldErrs collects validation messages whose key shares a prefix, so a
	// form can print every "entry.N" error under the one textarea they came
	// from. Sorted by key so line-3's error never jumps above line-1's.
	"fieldErrs": func(errs map[string]string, keyPrefix string) []string {
		keys := make([]string, 0, len(errs))
		for k := range errs {
			if strings.HasPrefix(k, keyPrefix) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			out = append(out, errs[k])
		}
		return out
	},
}

type libraryNavView struct {
	View any
	Tab  string
}

// eventBadgeParts maps an event kind to the badge the activity table paints. It
// is the only such mapping: the dashboard payload ships the same pair (see
// newDashboardPayload), because the browser repaints that table after every poll.
// An unknown kind keeps its bare name as the label, so a new event shows up
// uncoloured rather than silently vanishing.
func eventBadgeParts(kind string) (class, label string) {
	class, label = "", kind
	switch kind {
	case store.EventSessionUp:
		class, label = "badge-success", "up"
	case store.EventSessionDown:
		class, label = "badge-danger", "down"
	case store.EventFlap:
		class, label = "badge-warning", "flap"
	case store.EventLimitHit:
		class, label = "badge-warning", "limit"
	case store.EventConfigApply:
		class, label = "badge-info", "config"
	case store.EventConfigRevert:
		class, label = "badge-info", "revert"
	case store.EventPrefixDrop:
		class, label = "badge-danger", "drop"
	case store.EventConfigDrift:
		class, label = "badge-warning", "drift"
	case store.EventIRRRefresh:
		class, label = "badge-info", "irr"
	case store.EventModelChange:
		class, label = "badge-info", "change"
	case store.EventBirdUnreach:
		class, label = "badge-danger", "bird down"
	case store.EventBirdReachable:
		class, label = "badge-success", "bird up"
	case store.EventInstanceDown:
		class, label = "badge-danger", "instance down"
	case store.EventInstanceUp:
		class, label = "badge-success", "instance up"
	case store.EventRPKIRestart:
		class, label = "badge-info", "rpki"
	case store.EventSessionToggle:
		class, label = "badge-info", "session"
	case store.EventAuth:
		class, label = "badge-info", "account"
	case store.EventBackup:
		class, label = "badge-info", "backup"
	}
	return class, label
}

// eventTableView keeps the table head and column widths out of reach of the
// dashboard's poll, which replaces only the rows in BodyID.
type eventTableView struct {
	BodyID string
	Events []store.Event
}

// A page that renders a remote view embeds remoteState and answers IsRemote; the
// Dashboard, timeline and session views predate that and carry InstanceRemote.
func isRemoteView(v any) bool {
	if remote, ok := v.(interface{ IsRemote() bool }); ok {
		return remote.IsRemote()
	}
	switch v := v.(type) {
	case DashboardView:
		return v.InstanceRemote
	case TimelineView:
		return v.InstanceRemote
	case SessionDetailView:
		return v.InstanceRemote
	default:
		return false
	}
}

func commaVal(v any) string {
	switch n := v.(type) {
	case int:
		return comma(n)
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return comma(i)
		}
		return n // not a number (e.g. an empty or "off" limit): pass through
	default:
		return fmt.Sprint(v)
	}
}

func comma(n int) string {
	s := strconv.Itoa(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	var b strings.Builder
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(s[i])
	}
	return sign + b.String()
}

func ratio(part, total int) float64 {
	if total <= 0 {
		return 0
	}
	return min(float64(part)/float64(total)*100, 100)
}

var tmpl = template.Must(template.New("").Funcs(funcs).ParseFS(templateFS, "templates/*.html"))

func render(w http.ResponseWriter, log *slog.Logger, name string, data any) {
	// Render into a buffer first: a mid-execution template error (nil method,
	// panicking func) must not leave a 200 with half-flushed HTML on the wire
	// followed by a superfluous WriteHeader. On success, copy the whole page.
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Error("template render failed", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func staticHandler() http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return http.FileServerFS(sub)
}
