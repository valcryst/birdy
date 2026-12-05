package store

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// The starter pack: martian / special-use space that should never be accepted
// from or announced to a BGP peer. Lists follow RFC 6890 and the NLNOG BGP
// filter guide. The "+" modifier matches the prefix and everything longer, so
// a single entry covers all more-specifics inside the block.
//
// These are seeded as ordinary rows tagged builtin, not hardcoded in the
// renderer: they are meant to be inspected, cloned and edited.
var (
	bogonsV4 = []string{
		"0.0.0.0/8",       // "this network"
		"10.0.0.0/8",      // RFC 1918 private
		"100.64.0.0/10",   // RFC 6598 carrier-grade NAT
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local
		"172.16.0.0/12",   // RFC 1918 private
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1 documentation
		"192.88.99.0/24",  // deprecated 6to4 relay anycast
		"192.168.0.0/16",  // RFC 1918 private
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2 documentation
		"203.0.113.0/24",  // TEST-NET-3 documentation
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved (includes 255.255.255.255/32)
	}
	bogonsV6 = []string{
		"::/8",           // includes ::/128 unspecified and ::1/128 loopback
		"100::/64",       // discard-only
		"100:0:0:1::/64", // dummy IPv6 prefix
		"2001:2::/48",    // benchmarking
		"2001:10::/28",   // deprecated ORCHID
		"2001:db8::/32",  // documentation
		"2002::/16",      // deprecated 6to4
		"3fff::/20",      // documentation
		"3ffe::/16",      // former 6bone
		"5f00::/16",      // segment-routing SIDs, not globally reachable
		"fc00::/7",       // unique local
		"fe80::/10",      // link-local
		"fec0::/10",      // deprecated site-local
		"ff00::/8",       // multicast
	}
)

// DefaultBogonPrefixes returns the shipped list for one address family, so the
// settings editor can offer "restore defaults" without duplicating it.
func DefaultBogonPrefixes(family string) []string {
	if family == FamilyV6 {
		return bogonsV6
	}
	return bogonsV4
}

// SeededPolicy is one of the built-in policies the starter seed plants. It is the
// single definition of that pack: seedPolicies writes it into the model, and the
// Adaptive builder offers it as a preset, so a preset cannot describe a policy
// the seed does not ship.
//
// AnnounceSets names the prefix sets an export policy announces. Only EXPORT_OWN
// carries any: the empty ANNOUNCE_* sets the seed creates for the operator's own
// aggregates.
type SeededPolicy struct {
	Policy
	AnnounceSets []string
}

// seededPrefixSet is a prefix set the seed plants empty for the operator to fill.
type seededPrefixSet struct {
	Name, Family, Description string
}

// AnnounceSetV4 and AnnounceSetV6 hold the operator's own aggregates. EXPORT_OWN
// announces them once they have entries.
const (
	AnnounceSetV4 = "ANNOUNCE_V4"
	AnnounceSetV6 = "ANNOUNCE_V6"
)

var seededAnnounceSets = []seededPrefixSet{
	{AnnounceSetV4, FamilyV4, "Your own IPv4 aggregates. Add them here, then announce them with EXPORT_OWN."},
	{AnnounceSetV6, FamilyV6, "Your own IPv6 aggregates. Add them here, then announce them with EXPORT_OWN."},
}

// seededPolicies ships the handful of policies that cover the common cases, so a
// fresh birdy can configure a real session without anyone first learning the
// policy model. They are ordinary editable rows tagged builtin.
//
// The prefix-length windows (8..24 v4, 12..48 v6) and the AS-path cap follow the
// NLNOG BGP filter guide.
var seededPolicies = []SeededPolicy{
	{Policy: Policy{
		Name:        "IMPORT_SANITY",
		Description: "Standard eBGP hygiene: no default route, no bogons, sane prefix lengths, no AS-path nonsense.",
		Direction:   DirImport, DefaultRoute: DefaultReject, RejectBogonPrefixes: true,
		MinLenV4: 8, MaxLenV4: 24, MinLenV6: 12, MaxLenV6: 48,
		RejectOwnASN: true, MaxASPathLen: 64, BogonASNs: BogonASNsAll,
	}},
	{Policy: Policy{
		Name:        "IMPORT_SANITY_PRIVATE_AS",
		Description: "Like IMPORT_SANITY, but tolerates private AS numbers in the path, for peers that legitimately use one.",
		Direction:   DirImport, DefaultRoute: DefaultReject, RejectBogonPrefixes: true,
		MinLenV4: 8, MaxLenV4: 24, MinLenV6: 12, MaxLenV6: 48,
		RejectOwnASN: true, MaxASPathLen: 64, BogonASNs: BogonASNsExceptPrivate,
	}},
	{Policy: Policy{
		Name:        "IMPORT_DEFAULT_ONLY",
		Description: "Accept nothing but the default route. For an upstream that only sends you 0.0.0.0/0.",
		Direction:   DirImport, DefaultRoute: DefaultOnly,
		RejectOwnASN: true, BogonASNs: BogonASNsOff,
	}},
	{Policy: Policy{
		Name:        "EXPORT_OWN",
		Description: "Announce only our own prefixes and nothing else. Attach the prefix set holding your aggregates. Until you do, this policy announces nothing.",
		Direction:   DirExport, RejectBogonPrefixes: true,
	}, AnnounceSets: seededAnnounceSetNames()},
	{Policy: Policy{
		Name:        "EXPORT_FULL_TABLE",
		Description: "Announce everything we have. For a customer buying full transit.",
		Direction:   DirExport, AnnounceEverything: true, RejectBogonPrefixes: true,
	}},
	{Policy: Policy{
		Name:        "EXPORT_DEFAULT_ONLY",
		Description: "Announce nothing but the default route.",
		Direction:   DirExport, AnnounceDefault: true, RejectBogonPrefixes: true,
	}},
	{Policy: Policy{
		Name:        "EXPORT_OWN_AND_CUSTOMERS",
		Description: "Announce everything our customers send us. Attach your own prefix set to also announce your aggregates. The safe default towards upstreams and IX peers.",
		Direction:   DirExport, AnnounceFromCustomer: true, RejectBogonPrefixes: true,
	}},
	{Policy: Policy{
		Name:        "EXPORT_DOWNSTREAM",
		Description: "Announce the default route plus what we learned from IX peers and customers, but not the full transit table. Attach your own prefix set to also announce your aggregates.",
		Direction:   DirExport, AnnounceDefault: true, AnnounceFromIX: true,
		AnnounceFromCustomer: true, RejectBogonPrefixes: true,
	}},
}

// SeededPolicies returns the built-in policies in seed order. The Adaptive builder
// derives its presets from this list, so a preset cannot describe a policy the
// native seed does not ship.
func SeededPolicies() []SeededPolicy {
	policies := make([]SeededPolicy, len(seededPolicies))
	for i, seeded := range seededPolicies {
		seeded.AnnounceSets = slices.Clone(seeded.AnnounceSets)
		policies[i] = seeded
	}
	return policies
}

func seededAnnounceSetNames() []string {
	names := make([]string, len(seededAnnounceSets))
	for i, set := range seededAnnounceSets {
		names[i] = set.Name
	}
	return names
}

func seedPolicies(tx *sql.Tx) error {
	for _, seeded := range seededPolicies {
		if err := seedPolicy(tx, seeded.Policy); err != nil {
			return err
		}
	}
	return nil
}

func seedPolicy(tx *sql.Tx, policy Policy) error {
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM policies WHERE name = ?`, policy.Name).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	cols, args := seedPolicyColumns(policy)
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ")
	q := fmt.Sprintf(`INSERT INTO policies (%s) VALUES (%s)`, strings.Join(cols, ", "), placeholders)
	if _, err := tx.Exec(q, args...); err != nil {
		return fmt.Errorf("seed policy %s: %w", policy.Name, err)
	}
	return nil
}

// seedPolicyColumns is the row of one seeded policy. The import half stays out of
// an export row and vice versa, the same way Validate zeroes the half the direction
// does not use, so the table defaults keep applying to the other half. The columns
// added to policies after the base schema (rov, origin_as_set_id, match_community,
// accept_blackhole) arrive in later migrations than this seed, so they are absent.
func seedPolicyColumns(policy Policy) ([]string, []any) {
	cols := []string{"name", "description", "direction", "builtin", "reject_bogon_prefixes", "created_at", "updated_at"}
	args := []any{policy.Name, policy.Description, policy.Direction, 1, policy.RejectBogonPrefixes, now(), now()}
	if policy.IsImport() {
		cols = append(cols, "default_route", "min_len_v4", "max_len_v4", "min_len_v6", "max_len_v6",
			"reject_own_asn", "max_as_path_len", "bogon_asns", "set_local_pref")
		args = append(args, policy.DefaultRoute, policy.MinLenV4, policy.MaxLenV4, policy.MinLenV6, policy.MaxLenV6,
			policy.RejectOwnASN, policy.MaxASPathLen, policy.BogonASNs, policy.SetLocalPref)
		return cols, args
	}
	cols = append(cols, "announce_everything", "announce_default", "announce_from_upstream",
		"announce_from_ix", "announce_from_customer")
	args = append(args, policy.AnnounceEverything, policy.AnnounceDefault, policy.AnnounceFromUpstream,
		policy.AnnounceFromIX, policy.AnnounceFromCustomer)
	return cols, args
}

// seededAnnouncePolicy is the export policy that announces the seeded empty sets
// for the operator's aggregates.
func seededAnnouncePolicy() (SeededPolicy, bool) {
	names := seededAnnounceSetNames()
	for _, seeded := range seededPolicies {
		if slices.Equal(seeded.AnnounceSets, names) {
			return seeded, true
		}
	}
	return SeededPolicy{}, false
}

// seedAnnounceSets creates the two prefix sets an operator will fill with their
// own aggregates, and points EXPORT_OWN at them.
//
// They ship EMPTY on purpose: birdy cannot know your address space, and an
// empty set announces nothing, which is the safe direction to be wrong in. The
// renderer skips an empty set with a comment rather than failing, and Lint tells
// you a session announcing nothing is probably not what you meant.
func seedAnnounceSets(tx *sql.Tx) error {
	ts := now()
	ids := map[string]int64{}
	for _, ps := range seededAnnounceSets {
		var id int64
		err := tx.QueryRow(`SELECT id FROM prefix_sets WHERE name = ?`, ps.Name).Scan(&id)
		switch err {
		case nil:
			ids[ps.Name] = id // an operator already made one; leave it alone
			continue
		case sql.ErrNoRows:
		default:
			return err
		}
		// originate: you must originate what you announce, so a static protocol
		// blackholes these aggregates once prefixes are added.
		res, err := tx.Exec(`
			INSERT INTO prefix_sets (name, description, family, originate, builtin, system, created_at, updated_at)
			VALUES (?, ?, ?, 1, 1, 0, ?, ?)`, ps.Name, ps.Description, ps.Family, ts, ts)
		if err != nil {
			return fmt.Errorf("seed %s: %w", ps.Name, err)
		}
		if ids[ps.Name], err = res.LastInsertId(); err != nil {
			return err
		}
	}

	// Attach both to EXPORT_OWN, but only if nobody has curated it already.
	announcing, found := seededAnnouncePolicy()
	if !found {
		return nil
	}
	var policyID int64
	err := tx.QueryRow(`SELECT id FROM policies WHERE name = ?`, announcing.Name).Scan(&policyID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	var attached int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM policy_prefix_sets WHERE policy_id = ?`, policyID).Scan(&attached); err != nil {
		return err
	}
	if attached > 0 {
		return nil
	}
	for i, name := range announcing.AnnounceSets {
		if _, err := tx.Exec(`INSERT INTO policy_prefix_sets (policy_id, set_id, position) VALUES (?, ?, ?)`,
			policyID, ids[name], i); err != nil {
			return fmt.Errorf("attach %s to %s: %w", name, announcing.Name, err)
		}
	}
	return nil
}

// seedRPKIServers ships Cloudflare's public RTR endpoint, disabled.
//
// Disabled matters: an enabled server means birdy renders a protocol that dials
// out to a third party, and that is a decision for the operator, not a default.
// Enabling it is one click; a local validator is the better answer.
func seedRPKIServers(tx *sql.Tx) error {
	const name = "cloudflare"
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM rpki_servers WHERE name = ?`, name).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	ts := now()
	_, err := tx.Exec(`
		INSERT INTO rpki_servers (name, description, host, port, enabled, refresh, retry, expire, created_at, updated_at)
		VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		name, "Cloudflare's public RTR endpoint. Enable it to get going; run your own validator for production.",
		"rtr.rpki.cloudflare.com", 8282, 900, 90, 172800, ts, ts)
	if err != nil {
		return fmt.Errorf("seed RPKI server %s: %w", name, err)
	}
	return nil
}

func seedStarterPack(tx *sql.Tx) error {
	packs := []struct {
		name, description, family string
		prefixes                  []string
	}{
		{"BOGONS_V4", "IPv4 martians and special-use space (RFC 6890). Never accept or announce.", FamilyV4, bogonsV4},
		{"BOGONS_V6", "IPv6 martians and special-use space (RFC 6890). Never accept or announce.", FamilyV6, bogonsV6},
	}
	ts := now()
	for _, p := range packs {
		// A name collision means an operator already made a set by this name;
		// leave theirs alone rather than clobbering it.
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM prefix_sets WHERE name = ?`, p.name).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		res, err := tx.Exec(`
			INSERT INTO prefix_sets (name, description, family, originate, builtin, system, created_at, updated_at)
			VALUES (?, ?, ?, 0, 1, 1, ?, ?)`, p.name, p.description, p.family, ts, ts)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i, prefix := range p.prefixes {
			if _, err := tx.Exec(`
				INSERT INTO prefix_set_entries (set_id, prefix, modifier, position)
				VALUES (?, ?, '+', ?)`, id, prefix, i); err != nil {
				return err
			}
		}
	}
	return nil
}
