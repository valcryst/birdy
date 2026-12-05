package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/floreabogdan/birdy/internal/store"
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
