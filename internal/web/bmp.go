package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/floreabogdan/birdy/internal/store"
)

// bmpView is the template data for GET /bmp and the JSON body of GET /api/bmp.
// The station list travels whole; the pager stays out because its links belong
// to the instance that renders them.
type bmpView struct {
	remoteState

	Active   string             `json:"-"`
	ReadOnly bool               `json:"-"`
	Stations []store.BMPStation `json:"stations"`
	// Live indexes the running BIRD protocols so a station's session state shows
	// up once a config carrying it has been applied.
	Live  map[string]protoRow `json:"live"`
	Pager Pager               `json:"-"`
	Flash string              `json:"-"`
}

const remoteBMPFailure = "Could not read the remote BMP state: "

var errRemoteBMPPayload = errors.New("the remote Birdy returned invalid BMP state")

// A station list may be null (the empty state); a null element would draw a
// station the target never named.
var bmpPayload = payloadShape{
	keys: []string{"stations", "live"},
	rows: []string{"stations"},
}

func (s *Server) buildBMPView() (bmpView, error) {
	stations, err := s.store.ListBMPStations()
	if err != nil {
		return bmpView{}, fmt.Errorf("list BMP stations: %w", err)
	}
	return bmpView{Active: "bmp", ReadOnly: s.readOnly, Stations: stations, Live: s.liveStates()}, nil
}

func (s *Server) selectedBMPView(r *http.Request) (bmpView, error) {
	id := selectedInstanceID(r)
	if id == 0 {
		return s.buildBMPView()
	}
	v := bmpView{Active: "bmp", ReadOnly: true, remoteState: remoteState{Remote: true}}
	if err := s.remoteBMP(r, id, &v); err != nil {
		v.RemoteErr = remoteBMPFailure + err.Error()
	}
	return v, nil
}

func (s *Server) remoteBMP(r *http.Request, id int64, v *bmpView) error {
	instance, ok, err := s.store.GetInstance(id)
	if err != nil {
		s.log.Error("could not resolve the selected instance", "instance", id, "error", err)
	}
	if err != nil || !ok {
		return errRemoteInstanceGone
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	body, err := s.remote(instance.BaseURL, instance.Token).FetchBMP(ctx)
	if err != nil {
		return err
	}
	if err := checkPayload(body, bmpPayload); err != nil {
		s.log.Error("incomplete remote BMP payload", "instance", id, "error", err)
		return errRemoteBMPPayload
	}
	if err := json.Unmarshal(body, v); err != nil {
		s.log.Error("invalid remote BMP payload", "instance", id, "error", err)
		return errRemoteBMPPayload
	}
	return nil
}

func (s *Server) handleBMPPage(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveBMPList(w, r)
		return
	}
	v, err := s.selectedBMPView(r)
	if err != nil {
		s.serverError(w, "read the BMP page", err)
		return
	}
	if !v.Remote {
		v.Flash = s.flashMsg(w, r)
	}
	offset, limit := parsePageParams(r)
	page := pageSlice(v.Stations, offset, limit)
	v.Pager = pagerFor(r, offset, limit, len(page), len(v.Stations))
	v.Stations = page
	render(w, s.log, "bmp.html", v)
}

func (s *Server) apiBMP(w http.ResponseWriter, r *http.Request) {
	v, err := s.selectedBMPView(r)
	if err != nil {
		s.serverError(w, "read the BMP state", err)
		return
	}
	if v.RemoteErr != "" {
		writeJSONError(w, http.StatusBadGateway, v.RemoteErr)
		return
	}
	writeJSON(w, v)
}

type bmpFormView struct {
	Active   string
	ReadOnly bool
	IsNew    bool
	Station  store.BMPStation
	Errs     map[string]string
	// StoredName is the name the station is saved under. A form re-rendered
	// after a failed rename posts back to it, not to the name the operator typed.
	StoredName string
}

func (s *Server) handleBMPNew(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveBMPNew(w, r)
		return
	}
	// Defaults matching the common case: the well-known BMP port, both RIB views
	// on, and BIRD's default send buffer.
	st := store.BMPStation{Port: 1790, Enabled: true, PrePolicy: true, PostPolicy: true}
	render(w, s.log, "bmp_form.html", bmpFormView{Active: "bmp", ReadOnly: s.readOnly, IsNew: true, Station: st})
}

func (s *Server) handleBMPEdit(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveBMPForm(w, r)
		return
	}
	st, ok := namedEntity(s, w, r, s.store.GetBMPStationByName, "BMP station")
	if !ok {
		return
	}
	render(w, s.log, "bmp_form.html", bmpFormView{Active: "bmp", ReadOnly: s.readOnly, Station: st})
}

func bmpFromForm(r *http.Request) store.BMPStation {
	return store.BMPStation{
		Name:          r.FormValue("name"),
		Description:   strings.TrimSpace(r.FormValue("description")),
		Address:       r.FormValue("address"),
		Port:          formInt(r, "port"),
		Enabled:       r.FormValue("enabled") == "on",
		PrePolicy:     r.FormValue("monitorPre") == "on",
		PostPolicy:    r.FormValue("monitorPost") == "on",
		TxBufferLimit: formInt(r, "txBufferLimit"),
	}
}

func (s *Server) handleBMPSave(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveBMPSave(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	isNew := r.PathValue("name") == ""
	st := bmpFromForm(r)

	if !isNew {
		existing, ok := namedEntity(s, w, r, s.store.GetBMPStationByName, "BMP station")
		if !ok {
			return
		}
		st.ID = existing.ID
	}

	errs := st.Validate()
	keepStoredName(errs, r.PathValue("name"), st.Name)
	if err := s.refuseTemplateName(st.Name, errs); err != nil {
		s.serverError(w, "check name", err)
		return
	}
	if len(errs) == 0 {
		var err error
		if isNew {
			_, err = s.store.CreateBMPStation(st)
		} else {
			err = s.store.UpdateBMPStation(st)
		}
		if err != nil {
			if isUniqueViolation(err) {
				errs["name"] = "A BMP station with this name already exists."
			} else {
				s.serverError(w, "save BMP station", err)
				return
			}
		}
	}
	if len(errs) == 0 {
		s.audit(r, savedVerb(isNew)+" BMP station "+st.Name)
		s.flashRedirect(w, r, "/bmp", "Saved "+st.Name, false)
		return
	}
	render(w, s.log, "bmp_form.html", bmpFormView{Active: "bmp", ReadOnly: s.readOnly, IsNew: isNew, StoredName: r.PathValue("name"), Station: st, Errs: errs})
}

func (s *Server) handleBMPDelete(w http.ResponseWriter, r *http.Request) {
	if adaptive, ok := s.localAdaptiveObjectMode(w, r); !ok {
		return
	} else if adaptive {
		s.handleAdaptiveBMPDelete(w, r)
		return
	}
	st, ok := namedEntity(s, w, r, s.store.GetBMPStationByName, "BMP station")
	if !ok {
		return
	}
	if err := s.store.DeleteBMPStation(st.ID); err != nil {
		s.serverError(w, "delete BMP station", err)
		return
	}
	s.audit(r, "deleted BMP station "+st.Name)
	s.flashRedirect(w, r, "/bmp", "Deleted "+st.Name, false)
}
