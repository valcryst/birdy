package web

import (
	"archive/zip"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/floreabogdan/birdy/internal/buildinfo"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// handleBackupDownload streams a single zip holding everything needed to rebuild
// birdy elsewhere: a fresh SQLite snapshot (the source of truth) and, in native mode,
// the current rendered bird.conf for reference, password-masked. One click to get a
// backup off the router's disk.
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	if s.snap == nil {
		http.Error(w, "snapshots not configured", http.StatusServiceUnavailable)
		return
	}
	// A temporary snapshot, removed once zipped: it never counts toward the
	// retained nightly set.
	snapPath, err := s.snap.CreateTempSnapshot(s.store)
	if err != nil {
		s.log.Error("backup snapshot failed", "error", err)
		http.Error(w, "failed to create snapshot", http.StatusInternalServerError)
		return
	}
	defer os.Remove(snapPath) // runs after dbFile.Close below
	dbFile, err := os.Open(snapPath)
	if err != nil {
		s.log.Error("backup read snapshot failed", "error", err)
		http.Error(w, "failed to read snapshot", http.StatusInternalServerError)
		return
	}
	defer dbFile.Close()

	confBytes := s.backupRenderedConfig()
	if confBytes == nil {
		s.auditTransfer(r, "downloaded a full backup (database only: no rendered config in this mode)")
	} else {
		s.auditTransfer(r, "downloaded a full backup (database and rendered config)")
	}
	writeBackupBundle(w, s.log, dbFile, confBytes)
}

// backupRenderedConfig is the config to include in a backup bundle, or nil. The
// rendered config is a convenience, regenerable from the database, so a render
// failure only omits it. Adaptive mode has nothing rendered to include: the
// operator's own files are the config, and they are not part of the bundle.
func (s *Server) backupRenderedConfig() []byte {
	mode, err := s.configMode()
	if err != nil || mode != store.ConfigModeNative {
		return nil
	}
	in, reason, err := s.renderInput(true)
	if err != nil || reason != "" {
		return nil
	}
	config, err := birdconf.Config(in)
	if err != nil {
		return nil
	}
	return []byte(config)
}

// writeBackupBundle streams the zip: a manifest, the database and, when the mode has
// one, the rendered config. A failed entry is logged and skips that file; the
// streaming response cannot be replaced by an error status at that point.
func writeBackupBundle(w http.ResponseWriter, log *slog.Logger, dbFile *os.File, confBytes []byte) {
	stamp := time.Now().UTC().Format("20060102T150405Z")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", "birdy-backup-"+stamp+".zip"))

	zw := zip.NewWriter(w)
	defer zw.Close()

	add := func(name string, data []byte) {
		entry, err := zw.Create(name)
		if err != nil {
			log.Error("backup zip entry failed", "name", name, "error", err)
			return
		}
		_, _ = entry.Write(data)
	}
	add("MANIFEST.txt", []byte(backupManifest(stamp, confBytes != nil)))
	entry, err := zw.Create("birdy.db")
	if err != nil {
		log.Error("backup zip entry failed", "name", "birdy.db", "error", err)
		return
	}
	if _, err := io.Copy(entry, dbFile); err != nil {
		log.Error("backup zip copy failed", "name", "birdy.db", "error", err)
	}
	if confBytes != nil {
		add("bird.conf", confBytes)
	}
}

// backupManifest describes what the bundle holds. It must not promise a rendered
// config the mode does not produce.
func backupManifest(stamp string, withConfig bool) string {
	manifest := fmt.Sprintf("birdy backup\nversion: %s\ncreated: %s\n\n"+
		"birdy.db: the complete model; restore it under Settings, or point a\n"+
		"          fresh birdy at it. This is the real backup.\n",
		buildinfo.Version, stamp)
	if withConfig {
		manifest += "bird.conf: the config birdy would write right now, for reference.\n" +
			"           Passwords are masked; the real ones live in birdy.db.\n"
	} else {
		manifest += "bird.conf: not in this bundle. This instance runs adaptive mode, where the\n" +
			"           config files on the router are the source of truth.\n"
	}
	return manifest
}
