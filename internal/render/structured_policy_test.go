package render

import (
	"strings"
	"testing"

	"github.com/valcryst/birdy-ng/internal/store"
)

func policyFilter(t *testing.T, filters []PolicyFilter, family string) PolicyFilter {
	t.Helper()
	for _, f := range filters {
		if f.Family == family {
			return f
		}
	}
	t.Fatalf("no %s filter in %+v", family, filters)
	return PolicyFilter{}
}

const structuredImportV4 = `filter imp_CUSTOMER_IN_v4
{
	# birdy-channel: ipv4 import
	# the default route is accepted like any other prefix
	if net != 0.0.0.0/0 && (net.len < 8 || net.len > 24) then reject "prefix length out of bounds";
	if net ~ BOGONS_V4 then reject "bogon prefix";
	if (64500, 666) ~ bgp_community then reject "matched community (64500, 666)";
	if ! (bgp_path.last ~ ORIGIN_ASNS) then reject;	# origin AS not in ORIGIN_ASNS
	if bgp_path.len > 64 then reject "AS path too long";
	if bgp_path ~ [64500] then reject "our own ASN in AS path";
	if bgp_path ~ BOGON_ASNS then reject "bogon ASN in AS path";
	bgp_local_pref = 200;
	bgp_community.empty;
	bgp_large_community.empty;
	bgp_large_community.delete((64500, 1, 9));
	bgp_community.add(NO_EXPORT);
	bgp_large_community.add(FROM_CUSTOMER);
	bgp_large_community.delete(RPKI_INVALID);
	# log only: invalid routes are tagged, not dropped
	if roa_check(rpki4, net, bgp_path.last) = ROA_INVALID then bgp_large_community.add(RPKI_INVALID);
	accept;
}

`

const structuredImportV6 = `filter imp_CUSTOMER_IN_v6
{
	# birdy-channel: ipv6 import
	# the default route is accepted like any other prefix
	if net != ::/0 && (net.len < 12 || net.len > 48) then reject "prefix length out of bounds";
	if net ~ BOGONS_V6 then reject "bogon prefix";
	if (64500, 666) ~ bgp_community then reject "matched community (64500, 666)";
	if ! (bgp_path.last ~ ORIGIN_ASNS) then reject;	# origin AS not in ORIGIN_ASNS
	if bgp_path.len > 64 then reject "AS path too long";
	if bgp_path ~ [64500] then reject "our own ASN in AS path";
	if bgp_path ~ BOGON_ASNS then reject "bogon ASN in AS path";
	bgp_local_pref = 200;
	bgp_community.empty;
	bgp_large_community.empty;
	bgp_large_community.delete((64500, 1, 9));
	bgp_community.add(NO_EXPORT);
	bgp_large_community.add(FROM_CUSTOMER);
	bgp_large_community.delete(RPKI_INVALID);
	# log only: invalid routes are tagged, not dropped
	if roa_check(rpki6, net, bgp_path.last) = ROA_INVALID then bgp_large_community.add(RPKI_INVALID);
	accept;
}

`

func TestStructuredImportPolicyRendersNativeChecks(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "CUSTOMER_IN", Direction: store.DirImport,
		DefaultRoute: store.DefaultAccept,
		MinLenV4:     8, MaxLenV4: 24, MinLenV6: 12, MaxLenV6: 48,
		BogonSetV4: "BOGONS_V4", BogonSetV6: "BOGONS_V6",
		BogonASSet:   "BOGON_ASNS",
		OriginASSet:  "ORIGIN_ASNS",
		MaxASPathLen: 64,
		ROV:          store.ROVLog, ROATableV4: "rpki4", ROATableV6: "rpki6",
		ROVLogTag: &store.CommunityDef{Name: "RPKI_INVALID", Large: true, A: 64500, B: 2, C: 1},
		LocalASN:  64500, RejectOwnASN: true,
		SetLocalPref:     200,
		MatchCommunities: []store.CommunityDef{{A: 64500, B: 666}},
		AddCommunities:   []store.CommunityDef{{Name: "NO_EXPORT", A: 65535, B: 65281}},
		RemoveCommunities: []store.CommunityDef{
			{Large: true, A: 64500, B: 1, C: 9},
		},
		RoleTags: []store.CommunityDef{
			{Name: "FROM_CUSTOMER", Large: true, A: 64500, B: 1, C: 3000},
		},
		ClearStandardCommunities: true,
		ClearLargeCommunities:    true,
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	if len(filters) != 2 {
		t.Fatalf("rendered %d filters, want one per family", len(filters))
	}

	if got := policyFilter(t, filters, "ipv4").Source; got != structuredImportV4 {
		t.Errorf("v4 filter:\n%s\nwant:\n%s", got, structuredImportV4)
	}
	// The v6 filter must read the v6 symbols only: one swapped binding would
	// compare an IPv6 route against an IPv4 set, which BIRD evaluates as false.
	if got := policyFilter(t, filters, "ipv6").Source; got != structuredImportV6 {
		t.Errorf("v6 filter:\n%s\nwant:\n%s", got, structuredImportV6)
	}
}

func TestStructuredROVLogTagStripsAnIncomingCopy(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "ROV_LOG", Direction: store.DirImport,
		ROV:        store.ROVLog,
		ROATableV4: "rpki4", ROATableV6: "rpki6",
		ROVLogTag:      &store.CommunityDef{Name: "RPKI_INVALID", Large: true, A: 64500, B: 2, C: 1},
		AddCommunities: []store.CommunityDef{{Name: "RPKI_INVALID", Large: true, A: 64500, B: 2, C: 1}},
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	wantV4 := `filter imp_ROV_LOG_v4
{
	# birdy-channel: ipv4 import
	bgp_large_community.add(RPKI_INVALID);
	bgp_large_community.delete(RPKI_INVALID);
	# log only: invalid routes are tagged, not dropped
	if roa_check(rpki4, net, bgp_path.last) = ROA_INVALID then bgp_large_community.add(RPKI_INVALID);
	accept;
}

`
	if got := policyFilter(t, filters, "ipv4").Source; got != wantV4 {
		t.Errorf("v4 filter:\n%s\nwant:\n%s", got, wantV4)
	}
	wantV6 := `filter imp_ROV_LOG_v6
{
	# birdy-channel: ipv6 import
	bgp_large_community.add(RPKI_INVALID);
	bgp_large_community.delete(RPKI_INVALID);
	# log only: invalid routes are tagged, not dropped
	if roa_check(rpki6, net, bgp_path.last) = ROA_INVALID then bgp_large_community.add(RPKI_INVALID);
	accept;
}

`
	if got := policyFilter(t, filters, "ipv6").Source; got != wantV6 {
		t.Errorf("v6 filter:\n%s\nwant:\n%s", got, wantV6)
	}
}

func TestStructuredDefaultRouteAndPrefixBounds(t *testing.T) {
	reject, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "REJECT", Direction: store.DirImport, DefaultRoute: store.DefaultReject,
		MinLenV4: 8, MaxLenV4: 24, BogonSetV4: "BOGONS_V4",
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	wantReject := `filter imp_REJECT_v4
{
	# birdy-channel: ipv4 import
	if net = 0.0.0.0/0 then reject "default route not accepted";
	if net.len < 8 || net.len > 24 then reject "prefix length out of bounds";
	if net ~ BOGONS_V4 then reject "bogon prefix";
	accept;
}

`
	if got := policyFilter(t, reject, "ipv4").Source; got != wantReject {
		t.Errorf("default-reject filter:\n%s\nwant:\n%s", got, wantReject)
	}

	// The default route is shorter than any minimum, so a policy that accepts
	// only the default must not then reject it on length.
	only, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "ONLY", Direction: store.DirImport, DefaultRoute: store.DefaultOnly,
		MinLenV4: 8, MaxLenV4: 24, BogonSetV4: "BOGONS_V4",
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	onlyV4 := policyFilter(t, only, "ipv4").Source
	if !strings.Contains(onlyV4, "\tif net != 0.0.0.0/0 then reject;\t# only the default route is accepted\n") {
		t.Errorf("default-only filter does not reject everything but the default:\n%s", onlyV4)
	}
	if strings.Contains(onlyV4, "net.len") {
		t.Errorf("default-only filter still carries the length window:\n%s", onlyV4)
	}
}

func TestStructuredAcceptOnlySetRejectsTheOtherFamily(t *testing.T) {
	allow := &store.PrefixSet{
		Name: "CUSTOMER_V4", Family: store.FamilyV4,
		Entries: []store.PrefixEntry{{Prefix: "203.0.113.0/24"}},
	}
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "ALLOW", Direction: store.DirImport, AcceptOnlySet: allow,
		BogonSetV4: "BOGONS_V4",
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	wantV4 := `filter imp_ALLOW_v4
{
	# birdy-channel: ipv4 import
	if net ~ BOGONS_V4 then reject "bogon prefix";
	if ! (net ~ CUSTOMER_V4) then reject;	# not in CUSTOMER_V4
	accept;
}

`
	if got := policyFilter(t, filters, "ipv4").Source; got != wantV4 {
		t.Errorf("v4 filter:\n%s\nwant:\n%s", got, wantV4)
	}
	wantV6 := `filter imp_ALLOW_v6
{
	# birdy-channel: ipv6 import
	# CUSTOMER_V4 is ipv4, so this policy permits nothing here.
	reject;
}

`
	if got := policyFilter(t, filters, "ipv6").Source; got != wantV6 {
		t.Errorf("v6 filter:\n%s\nwant:\n%s", got, wantV6)
	}

	allow.Disabled = true
	allow.Entries = nil
	disabled, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "ALLOW", Direction: store.DirImport, AcceptOnlySet: allow,
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	for _, f := range disabled {
		if !strings.Contains(f.Source, "\t# CUSTOMER_V4 is disabled, so this policy permits nothing here.\n\treject;\n") {
			t.Errorf("%s filter does not fail closed:\n%s", f.Family, f.Source)
		}
	}
}

const structuredExportV4 = `filter exp_CUSTOMER_OUT_v4
{
	# birdy-channel: ipv4 export
	if net ~ BOGONS_V4 then reject "bogon prefix";
	# EMPTY_V4 is empty, so it permits nothing yet
	if (net = 0.0.0.0/0) || (net ~ ANNOUNCE_V4) || (FROM_CUSTOMER ~ bgp_large_community) || (NO_EXPORT ~ bgp_community) then {
		bgp_community.empty;
		bgp_large_community.empty;
		bgp_large_community.delete((64500, 1, 9));
		bgp_community.add(ANNOUNCE_TAG);
		accept;
	}
	reject;	# not permitted by this policy
}

`

const structuredExportV6 = `filter exp_CUSTOMER_OUT_v6
{
	# birdy-channel: ipv6 export
	if net ~ BOGONS_V6 then reject "bogon prefix";
	# OFF_V6 is disabled, so it is not announced
	if (net = ::/0) || (net ~ ANNOUNCE_V6) || (FROM_CUSTOMER ~ bgp_large_community) || (NO_EXPORT ~ bgp_community) then {
		bgp_community.empty;
		bgp_large_community.empty;
		bgp_large_community.delete((64500, 1, 9));
		bgp_community.add(ANNOUNCE_TAG);
		accept;
	}
	reject;	# not permitted by this policy
}

`

func TestStructuredExportPolicyMatchesBeforeItsActions(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "CUSTOMER_OUT", Direction: store.DirExport,
		BogonSetV4: "BOGONS_V4", BogonSetV6: "BOGONS_V6",
		AnnounceDefault: true,
		AnnounceSets: []store.PrefixSet{
			{Name: "ANNOUNCE_V4", Family: store.FamilyV4, Entries: []store.PrefixEntry{{Prefix: "198.51.100.0/24"}}},
			{Name: "EMPTY_V4", Family: store.FamilyV4},
			{Name: "ANNOUNCE_V6", Family: store.FamilyV6, Entries: []store.PrefixEntry{{Prefix: "2001:db8::/32"}}},
			{Name: "OFF_V6", Family: store.FamilyV6, Disabled: true},
		},
		RoleTags:         []store.CommunityDef{{Name: "FROM_CUSTOMER", Large: true, A: 64500, B: 1, C: 3000}},
		MatchCommunities: []store.CommunityDef{{Name: "NO_EXPORT", A: 65535, B: 65281}},
		AddCommunities:   []store.CommunityDef{{Name: "ANNOUNCE_TAG", A: 64500, B: 100}},
		RemoveCommunities: []store.CommunityDef{
			{Large: true, A: 64500, B: 1, C: 9},
		},
		ClearStandardCommunities: true,
		ClearLargeCommunities:    true,
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	if got := policyFilter(t, filters, "ipv4").Source; got != structuredExportV4 {
		t.Errorf("v4 filter:\n%s\nwant:\n%s", got, structuredExportV4)
	}
	if got := policyFilter(t, filters, "ipv6").Source; got != structuredExportV6 {
		t.Errorf("v6 filter:\n%s\nwant:\n%s", got, structuredExportV6)
	}

	// The permit condition is read before any action: a policy that deletes the
	// community it matches on must still match the route it received.
	v4 := policyFilter(t, filters, "ipv4").Source
	if strings.Index(v4, "if ((") > strings.Index(v4, ".delete(") {
		t.Error("the actions run before the permit condition is read")
	}
	if got := strings.Count(v4, "accept;"); got != 1 {
		t.Errorf("the export filter has %d accepts, want one inside the permit branch", got)
	}
}

func TestStructuredAnnounceEverythingAppliesItsActions(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "ALL", Direction: store.DirExport, BogonSetV4: "BOGONS_V4",
		AnnounceEverything:    true,
		ClearLargeCommunities: true,
		AddCommunities:        []store.CommunityDef{{Name: "ANNOUNCE_TAG", A: 64500, B: 100}},
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	if len(filters) != 2 {
		t.Fatalf("rendered %d filters, want both families for announce-everything", len(filters))
	}
	want := `filter exp_ALL_v4
{
	# birdy-channel: ipv4 export
	if net ~ BOGONS_V4 then reject "bogon prefix";
	bgp_large_community.empty;
	bgp_community.add(ANNOUNCE_TAG);
	accept;
}

`
	if got := policyFilter(t, filters, "ipv4").Source; got != want {
		t.Errorf("v4 filter:\n%s\nwant:\n%s", got, want)
	}
}

func TestStructuredExportWithoutPermitAnnouncesNothing(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "DENY_ALL", Direction: store.DirExport,
		BogonSetV4: "BOGONS_V4",
		AnnounceSets: []store.PrefixSet{
			{Name: "OFF_V4", Family: store.FamilyV4, Disabled: true},
		},
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	if len(filters) != 1 {
		t.Fatalf("rendered %d filters, want only the family that names a set", len(filters))
	}
	want := `filter exp_DENY_ALL_v4
{
	# birdy-channel: ipv4 export
	if net ~ BOGONS_V4 then reject "bogon prefix";
	# OFF_V4 is disabled, so it is not announced
	reject;	# this policy names no route to announce
}

`
	if got := policyFilter(t, filters, "ipv4").Source; got != want {
		t.Errorf("deny-all filter:\n%s\nwant:\n%s", got, want)
	}
}

var structuredRefusalCases = []struct {
	name string
	edit func(*StructuredPolicy)
	want string
}{
	{"no name", func(s *StructuredPolicy) { s.Name = "" }, "must be a BIRD symbol"},
	{"name with a space", func(s *StructuredPolicy) { s.Name = "CUSTOMER IN" }, "must be a BIRD symbol"},
	{"name too long for the filter", func(s *StructuredPolicy) {
		s.Name = "P" + strings.Repeat("x", store.MaxPolicyNameLen)
	}, "inside BIRD's 64"},
	{"no direction", func(s *StructuredPolicy) { s.Direction = "" }, "direction"},
	{"binding is not a symbol", func(s *StructuredPolicy) { s.BogonSetV4 = "[ 10.0.0.0/8 ]" }, "not a BIRD symbol"},
	{"origin set is not a symbol", func(s *StructuredPolicy) { s.OriginASSet = "AS-CUSTOMER" }, "OriginASSet"},
	{"unknown default mode", func(s *StructuredPolicy) { s.DefaultRoute = "maybe" }, "DefaultRoute"},
	{"IPv4 bound out of range", func(s *StructuredPolicy) { s.MinLenV4 = 33 }, "MinLenV4/MaxLenV4"},
	{"IPv4 longest bound out of range", func(s *StructuredPolicy) { s.MaxLenV4 = 33 }, "MinLenV4/MaxLenV4"},
	{"IPv4 bound inverted", func(s *StructuredPolicy) { s.MinLenV4 = 24; s.MaxLenV4 = 8 }, "shortest prefix length"},
	{"IPv6 bound negative", func(s *StructuredPolicy) { s.MinLenV6 = -1 }, "MinLenV6/MaxLenV6"},
	{"AS path bound out of range", func(s *StructuredPolicy) { s.MaxASPathLen = 256 }, "MaxASPathLen"},
	{"local pref out of range", func(s *StructuredPolicy) { s.SetLocalPref = 1 << 32 }, "SetLocalPref"},
	{"no rule", func(s *StructuredPolicy) { *s = StructuredPolicy{Name: "P", Direction: store.DirImport} }, "no rule for either address family"},
	{"unknown ROV mode", func(s *StructuredPolicy) { s.ROV = "maybe"; s.ROATableV4, s.ROATableV6 = "rpki4", "rpki6" }, "ROV"},
	{"ROV without any table", func(s *StructuredPolicy) {
		*s = StructuredPolicy{Name: "P", Direction: store.DirImport, ROV: store.ROVReject}
	}, "ROA table of ipv4 and ipv6"},
	{"ROV needs the table of every family it covers", func(s *StructuredPolicy) {
		s.ROV = store.ROVReject
		s.ROATableV4 = "rpki4"
		s.MaxASPathLen = 64 // a rule of its own in IPv6 as well
	}, "ROA table of ipv6"},
	{"log-only ROV without a tag", func(s *StructuredPolicy) { s.ROV = store.ROVLog; s.ROATableV4, s.ROATableV6 = "rpki4", "rpki6" }, "ROVLogTag"},
	{"tag without log-only ROV", func(s *StructuredPolicy) {
		s.ROVLogTag = &store.CommunityDef{Large: true, A: 64500, B: 1, C: 1}
		s.ROATableV4, s.ROATableV6 = "rpki4", "rpki6"
	}, "ROVLogTag"},
	{"own ASN without an ASN", func(s *StructuredPolicy) { s.RejectOwnASN = true }, "LocalASN"},
	{"standard community with a third part", func(s *StructuredPolicy) { s.AddCommunities = []store.CommunityDef{{A: 1, B: 2, C: 3}} }, "must be marked Large"},
	{"large community out of range", func(s *StructuredPolicy) {
		s.AddCommunities = []store.CommunityDef{{Large: true, A: 1, B: 2, C: 1 << 33}}
	}, "not a large community"},
	{"named community is not a symbol", func(s *StructuredPolicy) {
		s.RoleTags = []store.CommunityDef{{Name: "FROM-CUSTOMER", Large: true, A: 1, B: 2, C: 3}}
	}, "RoleTags[0]"},
	{"accept-only set without a name", func(s *StructuredPolicy) {
		s.AcceptOnlySet = &store.PrefixSet{Family: store.FamilyV4, Entries: []store.PrefixEntry{{Prefix: "203.0.113.0/24"}}}
	}, "AcceptOnlySet"},
	{"accept-only set with the wrong family", func(s *StructuredPolicy) {
		s.AcceptOnlySet = &store.PrefixSet{Name: "ALLOW", Family: "ipx", Entries: []store.PrefixEntry{{Prefix: "203.0.113.0/24"}}}
	}, "AcceptOnlySet"},
	{"accept-only set is empty", func(s *StructuredPolicy) { s.AcceptOnlySet = &store.PrefixSet{Name: "ALLOW", Family: store.FamilyV4} }, "is empty"},
	{"announce set without a name", func(s *StructuredPolicy) {
		s.Direction = store.DirExport
		s.BogonSetV4 = ""
		s.AnnounceSets = []store.PrefixSet{{Family: store.FamilyV4}}
	}, "AnnounceSets[0]"},
	{"announce set with the wrong family", func(s *StructuredPolicy) {
		s.Direction = store.DirExport
		s.BogonSetV4 = ""
		s.AnnounceSets = []store.PrefixSet{{Name: "ANNOUNCE", Family: "ipx"}}
	}, "AnnounceSets[0]"},
	{"export with the default route mode", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.DefaultRoute = store.DefaultReject }, "DefaultRoute"},
	{"export with prefix bounds", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.MinLenV4 = 8 }, "import settings"},
	{"export with an accept-only set", func(s *StructuredPolicy) {
		s.Direction = store.DirExport
		s.AcceptOnlySet = &store.PrefixSet{Name: "ALLOW", Family: store.FamilyV4, Entries: []store.PrefixEntry{{Prefix: "203.0.113.0/24"}}}
	}, "AcceptOnlySet"},
	{"export with an origin AS set", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.OriginASSet = "ORIGIN_ASNS" }, "OriginASSet"},
	{"export with a path limit", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.MaxASPathLen = 64 }, "MaxASPathLen"},
	{"export with a local pref", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.SetLocalPref = 200 }, "SetLocalPref"},
	{"export with an ROV check", func(s *StructuredPolicy) {
		s.Direction = store.DirExport
		s.ROV = store.ROVReject
		s.ROATableV4, s.ROATableV6 = "rpki4", "rpki6"
	}, "ROV is an import check"},
	{"export with a reserved AS set", func(s *StructuredPolicy) { s.Direction = store.DirExport; s.BogonASSet = "BOGON_ASNS" }, "BogonASSet is an import check"},
	{"import announcing everything", func(s *StructuredPolicy) { s.AnnounceEverything = true }, "AnnounceEverything"},
	{"import announcing the default", func(s *StructuredPolicy) { s.AnnounceDefault = true }, "AnnounceDefault"},
	{"import announcing sets", func(s *StructuredPolicy) {
		s.AnnounceSets = []store.PrefixSet{{Name: "ANNOUNCE", Family: store.FamilyV4}}
	}, "AnnounceSets"},
}

// ROV makes a family part of a policy only where a ROA table names it, so a policy
// can validate one family and leave the other alone.
func TestStructuredROVRidesOnTheFamiliesThePolicyCovers(t *testing.T) {
	filters, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "STRICT_V4", Direction: store.DirImport, ROV: store.ROVReject, ROATableV4: "rpki4",
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy: %v", err)
	}
	if len(filters) != 1 || filters[0].Family != "ipv4" {
		t.Fatalf("rendered %+v, want only the ipv4 filter", filters)
	}
	if !strings.Contains(filters[0].Source, "if roa_check(rpki4, net, bgp_path.last) = ROA_INVALID then reject") {
		t.Errorf("the v4 filter does not validate:\n%s", filters[0].Source)
	}
}

func TestStructuredPolicyRefusals(t *testing.T) {
	base := StructuredPolicy{Name: "P", Direction: store.DirImport, BogonSetV4: "BOGONS_V4"}
	for _, tc := range structuredRefusalCases {
		t.Run(tc.name, func(t *testing.T) {
			spec := base
			tc.edit(&spec)
			filters, err := RenderStructuredPolicy(spec)
			if err == nil {
				t.Fatalf("rendered %+v, want an error", filters)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// Every limit BIRD itself accepts must render; an off-by-one here refuses a valid policy.
func TestStructuredPolicyAcceptsTheLimits(t *testing.T) {
	_, err := RenderStructuredPolicy(StructuredPolicy{
		Name: "P" + strings.Repeat("x", store.MaxPolicyNameLen-1), Direction: store.DirImport,
		MinLenV4: 32, MaxLenV4: 32, MinLenV6: 0, MaxLenV6: 128,
		MaxASPathLen: 255, SetLocalPref: 4294967295,
		RejectOwnASN: true, LocalASN: 4294967295,
		AddCommunities: []store.CommunityDef{
			{A: 0, B: 65535},
			{Large: true, A: 0, B: 4294967295, C: 4294967295},
		},
	})
	if err != nil {
		t.Fatalf("RenderStructuredPolicy refused a policy at the limits: %v", err)
	}
}
