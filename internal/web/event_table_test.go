package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/store"
)

func TestDashboardAndTimelineDrawTheSameEventTable(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.InsertEvent(store.EventSessionUp, "edge_v4", "session established"); err != nil {
		t.Fatal(err)
	}

	const head = `<thead><tr><th class="col-time" title="UTC">Date / Time</th><th class="col-kind">Event</th><th class="col-peer">Peer</th><th>Message</th></tr></thead>`
	for _, path := range []string{"/", "/timeline"} {
		page := env.do(t, http.MethodGet, path, nil).Body.String()
		if !strings.Contains(page, head) {
			t.Errorf("%s does not draw the shared event table head", path)
		}
		if !strings.Contains(page, `<td class="event-peer mono" title="edge_v4">edge_v4</td>`) {
			t.Errorf("%s does not put the protocol in the Peer column", path)
		}
		if !strings.Contains(page, `<td class="event-message" title="session established">session established</td>`) {
			t.Errorf("%s does not put the message in the Message column", path)
		}
	}
}

func TestEventTableColoursInstanceAndAuditEvents(t *testing.T) {
	tests := []struct {
		name, kind, want string
	}{
		{"instance down", store.EventInstanceDown, `<span class="badge badge-danger">instance down</span>`},
		{"instance up", store.EventInstanceUp, `<span class="badge badge-success">instance up</span>`},
		{"operator change", store.EventModelChange, `<span class="badge badge-info">change</span>`},
		{"sign-in", store.EventAuth, `<span class="badge badge-info">account</span>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newTestEnv(t, false)
			if err := env.store.InsertEvent(tt.kind, "sr3", "event message"); err != nil {
				t.Fatal(err)
			}
			body := env.do(t, http.MethodGet, "/timeline", nil).Body.String()
			if !strings.Contains(body, tt.want) {
				t.Errorf("timeline renders no %s badge", tt.want)
			}
		})
	}
}

// The dashboard's activity table is repainted from this payload, so the badge
// has to arrive with the event. Without it dashboard.js has nothing to draw but
// the bare kind.
func TestDashboardAPICarriesTheEventBadge(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.InsertEvent(store.EventInstanceDown, "sr3", "instance unreachable"); err != nil {
		t.Fatal(err)
	}

	var payload struct {
		RecentEvents []struct {
			Kind       string `json:"kind"`
			Protocol   string `json:"protocol"`
			BadgeClass string `json:"badgeClass"`
			BadgeLabel string `json:"badgeLabel"`
		} `json:"recentEvents"`
	}
	body := env.do(t, http.MethodGet, "/api/dashboard", nil).Body.Bytes()
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("dashboard API is not JSON: %v", err)
	}
	// The badge list shadows the plain one in DashboardView; a duplicate key would
	// mean the shadow stopped working and the browser picked whichever came last.
	if n := strings.Count(string(body), `"recentEvents"`); n != 1 {
		t.Fatalf("dashboard API carries recentEvents %d times, want 1: %s", n, body)
	}
	if len(payload.RecentEvents) != 1 {
		t.Fatalf("dashboard API sent %d recent events, want 1: %s", len(payload.RecentEvents), body)
	}
	got := payload.RecentEvents[0]
	if got.Kind != store.EventInstanceDown || got.Protocol != "sr3" {
		t.Errorf("dashboard event = %+v, want kind %q and protocol %q", got, store.EventInstanceDown, "sr3")
	}
	if got.BadgeClass != "badge-danger" || got.BadgeLabel != "instance down" {
		t.Errorf("dashboard event badge = %q %q, want badge-danger and label %q", got.BadgeClass, got.BadgeLabel, "instance down")
	}
}

// The exports are a data format an operator diffs and archives, not a page: the
// badge stays in the dashboard payload.
func TestEventExportHasNoBadgeFields(t *testing.T) {
	env := newTestEnv(t, false)
	if err := env.store.InsertEvent(store.EventInstanceDown, "sr3", "instance unreachable"); err != nil {
		t.Fatal(err)
	}
	body := env.do(t, http.MethodGet, "/export/events?format=json", nil).Body.String()
	if !strings.Contains(body, store.EventInstanceDown) {
		t.Fatalf("events export does not contain the event: %s", body)
	}
	if strings.Contains(body, "badge") {
		t.Errorf("events export grew the dashboard's badge fields: %s", body)
	}
}
