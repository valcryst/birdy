package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"github.com/floreabogdan/birdy/internal/configdraft"
	"github.com/floreabogdan/birdy/internal/configmap"
)

// adaptiveDraftViewShape is the form a posted draft view token must have before it
// is compared; anything else is a form from before the token existed or a
// hand-built one.
var adaptiveDraftViewShape = regexp.MustCompile(`^\d+\.[0-9a-f]{16}$`)

// adaptiveDraftViewToken identifies the draft and config files a peer page was
// rendered from: the revision, then a fingerprint of what the revision alone cannot
// tell apart. The store counts revisions per row, so a confirmed draft frees the
// number for the next save and the same revision can name another draft; creation
// and update time, the draft's content and the files' logical hash tell them apart.
// hasDraft false yields revision 0.
//
// The password a draft stages is masked before hashing, so the token never lets a
// page reader test a guess against a session secret; the update time still moves
// when only the password changes.
func adaptiveDraftViewToken(draft configdraft.Draft, hasDraft bool, filesHash string) (string, error) {
	hash := sha256.New()
	revision := int64(0)
	if hasDraft {
		revision = draft.Revision
		changes, err := json.Marshal(withoutStagedPasswords(draft.Changes))
		if err != nil {
			return "", fmt.Errorf("fingerprint the config draft view: %w", err)
		}
		fmt.Fprintf(hash, "%d\x00%d\x00%d\x00%s\x00%s\x00%s\x00%s\x00", draft.Revision,
			draft.CreatedAt.UnixNano(), draft.UpdatedAt.UnixNano(), draft.BaseHash, draft.State, draft.TargetHash, changes)
	}
	fmt.Fprintf(hash, "%s", filesHash)
	return strconv.FormatInt(revision, 10) + "." + hex.EncodeToString(hash.Sum(nil)[:8]), nil
}

// withoutStagedPasswords copies the peer list with each staged password blanked
// and keeps whether one was staged.
func withoutStagedPasswords(changes configmap.Draft) configmap.Draft {
	masked := changes
	masked.Peers = append([]configmap.PeerDraft(nil), changes.Peers...)
	for at := range masked.Peers {
		if masked.Peers[at].Password != nil {
			blank := ""
			masked.Peers[at].Password = &blank
		}
	}
	return masked
}
