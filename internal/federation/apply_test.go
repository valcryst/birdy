package federation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// applyToStandIn asks a stand-in target that answers with the given response and
// returns the client's error, failing the test when the command is accepted.
func applyToStandIn(t *testing.T, status int, contentType, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	client := Client{BaseURL: srv.URL, Token: "secret", HTTP: loopbackClient}
	_, err := client.Apply(context.Background(), ApplyCommand{ExpectedHash: "abc"})
	if err == nil {
		t.Fatal("the answer was accepted")
	}
	if strings.Contains(err.Error(), "proxy page") || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("error quotes the target's bytes or URL: %q", err)
	}
	return err
}

// The answer boundary: only what the target shaped as this protocol's error
// object may reach an operator's flash, and an apply that does not name the
// pending version it armed is not a success.
func TestApplyAnswerBoundary(t *testing.T) {
	const hostile = "<html>internal proxy page with a secret</html>"
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		want        string
		wantRefusal bool
	}{
		{
			name:   "the target's refusal is kept",
			status: http.StatusConflict, contentType: "application/json",
			body: `{"error":"the config changed since your preview"}`, want: "the config changed since your preview",
			wantRefusal: true,
		},
		{
			name:   "an answer in another shape is not quoted",
			status: http.StatusBadGateway, contentType: "text/html",
			body: hostile, want: "remote Birdy returned HTTP 502",
		},
		{
			name:   "a success without the armed version is refused",
			status: http.StatusOK, contentType: "application/json",
			body: `{"message":"applied, trust me"}`, want: errApplyAnswerUnreadable.Error(),
		},
		{
			name:   "an older target's redirect is not a write path",
			status: http.StatusSeeOther, contentType: "text/html",
			body: hostile, want: ErrWriteNotOffered.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := applyToStandIn(t, tt.status, tt.contentType, tt.body)
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want %q", err, tt.want)
			}
			var refusal *RemoteRefusal
			if errors.As(err, &refusal) != tt.wantRefusal {
				t.Errorf("RemoteRefusal = %v, want %v", errors.As(err, &refusal), tt.wantRefusal)
			}
		})
	}
}
