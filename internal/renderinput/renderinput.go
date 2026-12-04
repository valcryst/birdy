// Package renderinput builds internal/render's input from the stored model
// alone, so the web UI and the local admin commands render the same config for
// the same model.
package renderinput

import (
	"time"

	"github.com/floreabogdan/birdy/internal/buildinfo"
	birdconf "github.com/floreabogdan/birdy/internal/render"
	"github.com/floreabogdan/birdy/internal/store"
)

// BuildInput returns a reason instead of an error when no config can be
// produced at all: birdy is not initialized, or the router ID and local ASN are
// unset.
//
// mask replaces session passwords with render.MaskedPassword; set it for
// anything an operator reads on screen, while a config for disk needs the real
// secrets.
func BuildInput(st *store.Store, mask bool) (birdconf.Input, string, error) {
	settings, ok, err := st.GetSettings()
	if err != nil {
		return birdconf.Input{}, "", err
	}
	if !ok {
		return birdconf.Input{}, "birdy is not initialized.", nil
	}
	lists, err := loadModelLists(st)
	if err != nil {
		return birdconf.Input{}, "", err
	}
	in := inputFromModel(settings, lists, mask)
	if settings.RouterID == "" || !settings.LocalASN.Valid {
		return in, "Set the router ID and local ASN before a config can be rendered.", nil
	}
	return in, "", nil
}

// modelLists is what one render draws from, with each peer's policy chains
// attached because the renderer calls those policies by name.
type modelLists struct {
	peers       []store.Peer
	templates   []store.PeerTemplate
	prefixSets  []store.PrefixSet
	asSets      []store.ASSet
	policies    []store.Policy
	communities []store.CommunityDef
	rpkiServers []store.RPKIServer
	bmpStations []store.BMPStation
	statics     []store.StaticRoute
	bogonASNs   []store.BogonASN
}

func loadModelLists(st *store.Store) (modelLists, error) {
	var lists modelLists
	var err error
	if lists.peers, err = loadPeersWithPolicies(st); err != nil {
		return modelLists{}, err
	}
	if lists.prefixSets, err = st.ListPrefixSets(); err != nil {
		return modelLists{}, err
	}
	if lists.asSets, err = st.ListASSets(); err != nil {
		return modelLists{}, err
	}
	if lists.policies, err = st.ListPolicies(); err != nil {
		return modelLists{}, err
	}
	if lists.communities, err = st.ListCommunityDefs(); err != nil {
		return modelLists{}, err
	}
	if lists.templates, err = st.ListPeerTemplates(); err != nil {
		return modelLists{}, err
	}
	if lists.rpkiServers, err = st.ListRPKIServers(); err != nil {
		return modelLists{}, err
	}
	if lists.bmpStations, err = st.ListBMPStations(); err != nil {
		return modelLists{}, err
	}
	if lists.statics, err = st.ListStaticRoutes(); err != nil {
		return modelLists{}, err
	}
	if lists.bogonASNs, err = st.ListBogonASNs(); err != nil {
		return modelLists{}, err
	}
	return lists, nil
}

func loadPeersWithPolicies(st *store.Store) ([]store.Peer, error) {
	peers, err := st.ListPeers()
	if err != nil {
		return nil, err
	}
	for i := range peers {
		imports, exports, err := st.PeerPolicies(peers[i].ID)
		if err != nil {
			return nil, err
		}
		peers[i].ImportPolicies, peers[i].ExportPolicies = imports, exports
	}
	return peers, nil
}

func inputFromModel(settings store.Settings, lists modelLists, mask bool) birdconf.Input {
	return birdconf.Input{
		RouterID:          settings.RouterID,
		LocalASN:          settings.LocalASN.Int64,
		PrefixSets:        lists.prefixSets,
		ASSets:            lists.asSets,
		Policies:          lists.policies,
		RPKIServers:       lists.rpkiServers,
		Peers:             lists.peers,
		Templates:         lists.templates,
		BogonASNs:         lists.bogonASNs,
		StaticRoutes:      lists.statics,
		BMPStations:       lists.bmpStations,
		Communities:       lists.communities,
		RRClusterID:       settings.RRClusterID,
		KernelPrefSrcV4:   settings.KernelPrefSrcV4,
		KernelPrefSrcV6:   settings.KernelPrefSrcV6,
		KernelExportBGPV4: settings.KernelExportBGPV4,
		KernelExportBGPV6: settings.KernelExportBGPV6,
		RawConfig:         settings.RawConfig,
		Version:           buildinfo.Version,
		Generated:         time.Now(),
		MaskSecrets:       mask,

		KernelNetlinkRxBufferMB: settings.KernelNetlinkRxBufferMB,
	}
}
