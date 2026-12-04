package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/floreabogdan/birdy/internal/store"
)

// confirmSpec describes a destructive action's server-rendered confirmation.
// Post is built from a whitelisted template and a validated path parameter —
// never from an untrusted URL — so /confirm can't be turned into an open
// POST-redirect. This backs the no-JS path; with JS, the danger link is
// intercepted for an inline confirm-and-POST (see ui.js).
type confirmSpec struct {
	title   string
	message string // when needsTarget, a single %s is replaced with the target label
	post    string // when needsTarget, a single %s is replaced with the escaped target
	label   string // confirm button text
	cancel  string // where the Cancel link returns to
	// needsTarget is true for actions scoped to a named/identified object
	// (delete peer X); false for whole-instance actions (adopt, revoke legacy).
	needsTarget bool
}

var confirmSpecs = map[string]confirmSpec{
	"peer-delete": {
		title: "Delete peer", message: "Delete peer %s? This only changes birdy's model. The running BIRD session is untouched until you apply.",
		post: "/peers/%s/delete", label: "Delete peer", cancel: "/peers", needsTarget: true,
	},
	// The session levers act on BIRD straight away, which no other peer action does:
	// the wording has to say so, because the files keep what they declare.
	"peer-session-disable": {
		title: "Disable session in BIRD",
		message: "Disable %s in BIRD now? BIRD shuts the BGP session immediately. The config files are not touched" +
			" and no draft is stored, so a reconfigure or restart puts the session back to the state the block declares.",
		post: "/peers/%s/disable", label: "Disable session", cancel: "/peers", needsTarget: true,
	},
	"peer-session-enable": {
		title: "Enable session in BIRD",
		message: "Enable %s in BIRD now? BIRD starts the BGP session immediately. The config files are not touched" +
			" and no draft is stored, so a reconfigure or restart puts the session back to the state the block declares.",
		post: "/peers/%s/enable", label: "Enable session", cancel: "/peers", needsTarget: true,
	},
	"alert-delete": {
		title: "Delete alert destination", message: "Delete alert destination %s?",
		post: "/alerts/%s/delete", label: "Delete", cancel: "/alerts", needsTarget: true,
	},
	"instance-delete": {
		title: "Remove remote instance", message: "Remove remote instance %s? Its dashboard tile and health history are dropped; the remote Birdy is untouched.",
		post: "/instances/%s/delete", label: "Remove", cancel: "/instances", needsTarget: true,
	},
	"instance-token-revoke": {
		title: "Revoke dashboard token", message: "Revoke this remote dashboard token? Any observer using it loses access immediately.",
		post: "/settings/instance-token/%s/revoke", label: "Revoke", cancel: "/settings", needsTarget: true,
	},
	"instance-token-revoke-all": {
		title: "Revoke legacy token", message: "Revoke the legacy remote dashboard token now? Any observer still using it loses access immediately.",
		post: "/settings/instance-token/revoke", label: "Revoke", cancel: "/settings",
	},
	"adopt": {
		title: "Adopt this config", message: "Back up the current bird.conf and let birdy manage it from now on? A hand-managed file is preserved as a backup first.",
		post: "/apply/adopt", label: "Adopt config", cancel: "/changes",
	},
}

type confirmView struct {
	Active    string
	ReadOnly  bool
	Title     string
	Message   string
	Post      string
	Label     string
	Cancel    string
	DraftView string
}

// handleConfirm renders the no-JS confirmation interstitial for a destructive
// action. The action is a whitelisted key, and any target is validated before
// it is placed in the POST path, so this handler cannot be coerced into posting
// to an arbitrary URL. The POST it renders is still gated by auth, read-only,
// and the same-origin write check like any other.
func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	action := r.URL.Query().Get("do")
	spec, ok := confirmSpecs[action]
	if !ok {
		http.NotFound(w, r)
		return
	}
	post, message, title, label := spec.post, spec.message, spec.title, spec.label
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if spec.needsTarget {
		if target == "" || strings.ContainsAny(target, "/\\\r\n") {
			http.Error(w, "invalid confirmation target", http.StatusBadRequest)
			return
		}
		post = fmt.Sprintf(spec.post, url.PathEscape(target))
		message = fmt.Sprintf(spec.message, target)
	}
	// Two actions mean different things per mode: adopting takes over a file birdy
	// replaces, or records the files it keeps editing; deleting drops a model row, or
	// stages the removal of one block from the operator's own files. The interstitial
	// must not promise the wrong one.
	var draftView string
	if action == "adopt" || action == "peer-delete" {
		mode, err := s.configMode()
		if err != nil {
			s.serverError(w, "read the config mode", err)
			return
		}
		if mode == store.ConfigModeAdaptive {
			switch action {
			case "adopt":
				message = "Record the current config files as the state birdy compares every apply against?" +
					" Nothing is written and BIRD is not reloaded."
			case "peer-delete":
				// The staged removal is a draft save, which refuses without the view its
				// page was rendered from; the overview's link names it, this page posts it.
				// It cannot travel in the inline confirm, which posts an empty form.
				draftView = strings.TrimSpace(r.URL.Query().Get("view"))
				if !adaptiveDraftViewShape.MatchString(draftView) {
					http.Error(w, "the removal needs the config draft view it was opened from", http.StatusBadRequest)
					return
				}
				title = "Stage the removal"
				label = "Stage removal"
				message = fmt.Sprintf("Stage the removal of peer %s? The pending draft drops this block; the config"+
					" files and BIRD stay as they are until you apply it under Changes, and the include file keeps"+
					" its place even when this was its only block.", target)
			}
		}
	}
	render(w, s.log, "confirm.html", confirmView{
		ReadOnly: s.readOnly, Title: title, Message: message, Post: post, Label: label, Cancel: spec.cancel,
		DraftView: draftView,
	})
}
