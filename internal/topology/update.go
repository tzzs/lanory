package topology

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/database"
	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

// UpdateEngine reconciles one discovery run into the store.
//
// The rules it exists to enforce:
//
//   - Discovery never deletes. A device that disappears from the neighbour table
//     is marked unverified, not removed: a device being asleep is not the same
//     as a device being gone, and a deleted device loses its name, its type and
//     its history.
//   - User intent wins. A manual device, a locked edge and a user-confirmed
//     relation are never overwritten by an automatic pass, whatever the fresh
//     evidence says.
//   - Every inferred edge carries its evidence. The raw collector line that
//     produced an edge is stored in discovery_evidence with
//     subject_type 'edge', so the UI can always answer "why does Lanory think
//     this?".
//   - Speed and state changes are detected and reported, not silently absorbed.
//
// The engine is deliberately idempotent: running it twice with the same
// observations leaves the store in the same state, and does not duplicate
// devices or edges.
type UpdateEngine struct {
	store *database.Store
	ident DeviceIngestor
	bus   Publisher

	// Now is the clock used for observations; overridden in tests.
	Now func() time.Time
}

// DeviceIngestor is the slice of device.Engine the update engine needs.
//
// Declared as an interface so the topology package does not depend on the
// identity engine's implementation, and so tests can substitute a simple
// resolver.
type DeviceIngestor interface {
	Resolve(ing Ingest) (*model.Device, bool, error)
}

// Ingest mirrors device.Ingest without importing internal/device.
//
// It duplicates the field set on purpose: internal/device imports
// internal/discovery, and importing it here would create a dependency cycle the
// moment discovery needs a topology type. The adapter in the wiring layer
// converts one to the other.
type Ingest struct {
	MAC            string
	Hostname       string
	HostnameSource model.DiscoverySource
	TypeSource     model.DiscoverySource
	Vendor         string
	Addresses      []discovery.AddressObservation
	Source         model.DiscoverySource
	ObservedAt     time.Time
	StrongID       string
	StrongIDType   model.IdentityType
	ClientID       string
	TypeHint       model.DeviceType
}

// Publisher is the slice of the event bus the engine needs.
type Publisher interface {
	PublishTopologyUpdated(reason string)
	PublishLinkUpdated(e *model.TopologyEdge, reason string)
	PublishDeviceUpdated(d *model.Device, reason string)
}

// NewUpdateEngine returns an update engine writing through store.
func NewUpdateEngine(store *database.Store, bus Publisher) *UpdateEngine {
	return &UpdateEngine{store: store, bus: bus, Now: func() time.Time { return time.Now().UTC() }}
}

// WithIngestor injects the identity resolver. Without one the engine can still
// update interfaces and edges, but it cannot create devices.
func (u *UpdateEngine) WithIngestor(i DeviceIngestor) *UpdateEngine {
	u.ident = i
	return u
}

// UpdateResult counts what one reconciliation did.
type UpdateResult struct {
	// Observations is the number of discovery results processed.
	Observations int
	// DevicesCreated and DevicesUpdated count device writes.
	DevicesCreated int
	DevicesUpdated int
	// InterfacesUpdated counts interface writes.
	InterfacesUpdated int
	// EdgesCreated and EdgesUpdated count edge writes.
	EdgesCreated int
	EdgesUpdated int
	// EdgesUnverified counts edges that lost their evidence this run.
	EdgesUnverified int
	// EvidenceSaved counts discovery_evidence rows written.
	EvidenceSaved int
	// StateChanges lists the device state transitions detected.
	StateChanges []StateChange
	// SpeedChanges lists the link speed transitions detected.
	SpeedChanges []SpeedChange
	// Errors collects non-fatal per-observation problems.
	Errors []error
}

// StateChange is a detected device state transition.
type StateChange struct {
	DeviceID string
	Name     string
	Old      model.DeviceState
	New      model.DeviceState
	Reason   string
}

// SpeedChange is a detected interface speed transition.
type SpeedChange struct {
	InterfaceID string
	Name        string
	OldMbps     int
	NewMbps     int
}

// Update reconciles a discovery summary into the store.
//
// A failure on one observation is recorded and the rest continue: a single bad
// row must not cost the user the whole scan.
func (u *UpdateEngine) Update(ctx context.Context, summary *discovery.RunSummary) (*UpdateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if u.store == nil {
		return nil, errors.New("topology: update engine has no store")
	}
	res := &UpdateResult{}

	at := u.now()
	if summary != nil {
		// Group the observations by what they tell us, so the reconciliation
		// happens once per device rather than once per result.
		batch := newObservationBatch(summary.Results, at)
		res.Observations = len(summary.Results)
		// Only an actual, completed read can disprove old relationships.
		// Legacy full-snapshot callers without a run list supply FDB data.
		batch.completed[model.CollectorBridgeFDB] = summary.Completed(model.CollectorBridgeFDB) || (summary.Collectors == nil && !summary.Cancelled)
		batch.completed[model.CollectorWireless] = summary.Completed(model.CollectorWireless)
		batch.completed[model.CollectorLLDP] = summary.Completed(model.CollectorLLDP)

		if err := u.applyInterfaces(ctx, batch, res); err != nil {
			res.Errors = append(res.Errors, err)
		}
		if err := u.applyDevices(ctx, batch, res); err != nil {
			res.Errors = append(res.Errors, err)
		}
		if err := u.applyEdges(ctx, batch, res); err != nil {
			res.Errors = append(res.Errors, err)
		}
		if err := u.markStale(ctx, batch, at, res); err != nil {
			res.Errors = append(res.Errors, err)
		}
	}

	if u.bus != nil {
		u.bus.PublishTopologyUpdated(u.summaryReason(res))
	}
	return res, nil
}

// summaryReason renders a short cause string for the topology.updated event.
func (u *UpdateEngine) summaryReason(res *UpdateResult) string {
	parts := []string{"discovery"}
	if res.DevicesCreated > 0 {
		parts = append(parts, fmt.Sprintf("%d new", res.DevicesCreated))
	}
	if res.EdgesCreated > 0 {
		parts = append(parts, fmt.Sprintf("%d links", res.EdgesCreated))
	}
	if res.EdgesUnverified > 0 {
		parts = append(parts, fmt.Sprintf("%d unverified", res.EdgesUnverified))
	}
	return strings.Join(parts, ", ")
}

func (u *UpdateEngine) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now().UTC()
}

// ---------------------------------------------------------------------------
// observation batch
// ---------------------------------------------------------------------------

// observationBatch groups the raw results by the entity they describe.
type observationBatch struct {
	interfaces []discovery.InterfaceObservation
	addresses  []discovery.AddressObservation
	neighbors  []discovery.NeighborObservation
	fdb        []discovery.FDBObservation
	leases     []discovery.LeaseObservation
	links      []discovery.LinkObservation
	generic    []discovery.Result
	mdns       []discovery.Result

	// byMAC collects everything known about one MAC address.
	byMAC     map[string]*macFacts
	completed map[string]bool
	observed  map[edgeObservation]bool

	// host is the local machine's self description, when a collector supplied one.
	host *hostFacts

	// byIP collects observations that identify a host only by address: an ICMP
	// echo reply proves a host is there but carries no MAC. Without this bucket
	// an active scan could report seven reachable hosts and the update engine
	// would silently drop every one of them.
	byIP map[string]*ipFacts

	at time.Time
}

// macFacts is everything the run learned about a single MAC.
type macFacts struct {
	MAC            string
	Vendor         string
	Hint           model.DeviceType
	Hostname       string
	HostnameSource model.DiscoverySource
	ClientID       string
	Router         bool

	// Ports lists every (bridge, port) the MAC was learned on.
	Ports []macPort
	// Addresses are the addresses the MAC owns.
	Addresses []discovery.AddressObservation
	// Sources are the collectors that observed it.
	Sources map[model.DiscoverySource]bool
	// LastSeen is the newest observation timestamp.
	LastSeen time.Time
	// Lease is the DHCP lease, when there is one.
	Lease *discovery.LeaseObservation
	// NeighborState is the strongest neighbour state observed.
	NeighborState model.NeighborState
	// Router marks an IPv6 neighbour that advertises itself as a router.
	RouterFlag bool
	// Evidence is the raw lines that produced the facts.
	Evidence []evidenceLine
	// deviceID is filled in once the identity engine has resolved the MAC.
	deviceID string
}

// hostFacts is the local machine's own identity, as reported by the OpenWrt
// collector.
type hostFacts struct {
	Hostname     string
	Model        string
	Manufacturer string
	Firmware     string
}

// apply applies the description to the router device, preserving anything the
// user has already set.
func (h *hostFacts) apply(dev *model.Device, store interface {
	UpsertDevice(*model.Device) error
}) error {
	if h == nil || dev == nil || dev.IsLocked {
		return nil
	}
	changed := false
	name := h.Model
	if name == "" {
		name = h.Hostname
	}
	if !dev.IsManual && name != "" && isHostPlaceholder(dev.Name) {
		dev.Name = name
		changed = true
	}
	if h.Hostname != "" && dev.Hostname == "" {
		dev.Hostname = h.Hostname
		changed = true
	}
	if h.Manufacturer != "" && dev.Manufacturer == "" {
		dev.Manufacturer = h.Manufacturer
		changed = true
	}
	if h.Model != "" && dev.Model == "" {
		dev.Model = h.Model
		changed = true
	}
	if h.Firmware != "" && dev.Description == "" {
		dev.Description = h.Firmware
		changed = true
	}
	if changed {
		return store.UpsertDevice(dev)
	}
	return nil
}

// Accept only the actual generated shapes, not names such as "Unknown camera".
func isHostPlaceholder(name string) bool {
	if name == "" || name == "Unknown device" {
		return true
	}
	value, ok := strings.CutPrefix(name, "Unknown ")
	if !ok {
		return false
	}
	if net.ParseIP(value) != nil {
		return true
	}
	if len(value) == 8 && value[2] == ':' && value[5] == ':' {
		value = strings.ReplaceAll(value, ":", "")
	}
	return len(value) == 6 && strings.IndexFunc(strings.ToLower(value), func(r rune) bool {
		return !strings.ContainsRune("0123456789abcdef", r)
	}) == -1
}

// ipFacts is everything the run learned about a host that has an address but no
// MAC yet.
//
// It exists so a reachability observation is not discarded. The device is
// created at low confidence and without a MAC identity; a later ARP, NDP or DHCP
// observation merges into it through the address, which is exactly the
// precedence order the identity engine documents.
type ipFacts struct {
	Address string
	Family  model.AddressFamily
	// Interface is the local interface the host was seen on, when known.
	Interface string
	// Sources are the collectors that observed it.
	Sources map[model.DiscoverySource]bool
	// LastSeen is the newest observation timestamp.
	LastSeen time.Time
	// Hostname is only ever present when another collector supplied it.
	Hostname string
	// Evidence is the raw lines that produced the facts.
	Evidence []evidenceLine
	// deviceID is filled in once the identity engine resolved the address.
	deviceID string
}

// macPort is one (bridge, port, speed) observation.
type macPort struct {
	Kind      model.EdgeType
	Raw       string
	Bridge    string
	Port      string
	SpeedMbps int
	VLANID    int
	EntryType model.FDBEntryType
	Source    model.DiscoverySource
	Observed  time.Time
}

// evidenceLine is the raw text that supports one inference.
type evidenceLine struct {
	Collector    string
	EvidenceType string
	Raw          string
	ObservedAt   time.Time
}

// newObservationBatch groups the results.
func newObservationBatch(results []discovery.Result, at time.Time) *observationBatch {
	b := &observationBatch{
		byMAC:     map[string]*macFacts{},
		completed: map[string]bool{},
		observed:  map[edgeObservation]bool{},
		byIP:      map[string]*ipFacts{},
		at:        at,
	}
	var names []discovery.Result
	for _, r := range results {
		switch {
		case r.Source == model.SourceUCI && r.Attributes["kind"] == "static_hostname":
			names = append(names, r)
		case r.Interface != nil:
			b.interfaces = append(b.interfaces, *r.Interface)
		case r.Address != nil && r.Source == model.SourceMDNS:
			// A service target can point to an arbitrary address. Keep these
			// claims separate from observations that establish an identity.
			b.mdns = append(b.mdns, r)
		case r.Address != nil && r.Source == model.SourceSSDP:
			a := r.Address
			if a.Address == "" || r.Attributes["service"] == "" {
				continue
			}
			f := b.ip(a.Address, r.Source, nonzero(r.ObservedAt, at))
			f.Family = a.Family
			f.Interface = a.Interface
			f.Evidence = append(f.Evidence, evidenceLine{
				Collector: model.CollectorSSDP, EvidenceType: "ssdp",
				Raw:        fmt.Sprintf("%s dev %s NOTIFY %s", a.Address, a.Interface, r.Attributes["service"]),
				ObservedAt: nonzero(r.ObservedAt, at),
			})
		case r.Address != nil:
			b.addresses = append(b.addresses, *r.Address)
			if r.Address.MAC != "" {
				b.mac(r.Address.MAC, r.Source, r.ObservedAt).addAddress(*r.Address)
			}
		case r.Neighbor != nil:
			b.neighbors = append(b.neighbors, *r.Neighbor)
			if r.Neighbor.MAC == "" && r.Neighbor.Address != "" {
				// No MAC. Two very different cases hide here:
				//
				//   - a reachable host from an ICMP sweep: a real device that
				//     we simply cannot identify yet, which must be kept;
				//   - an INCOMPLETE or FAILED neighbour entry: address
				//     resolution failed, there is no evidence any device exists
				//     at that address at all.
				//
				// Only the first may become a device. Treating a failed ARP
				// entry as a host would manufacture phantom devices from the
				// kernel's negative cache.
				if isPositiveNeighborState(r.Neighbor.State) {
					b.ip(r.Neighbor.Address, r.Source, r.ObservedAt).addNeighbor(*r.Neighbor)
				}
				continue
			}
			if r.Neighbor.MAC != "" {
				f := b.mac(r.Neighbor.MAC, r.Source, r.ObservedAt)
				f.addAddress(discovery.AddressObservation{
					Address:   r.Neighbor.Address,
					Family:    r.Neighbor.Family,
					Interface: r.Neighbor.Interface,
					MAC:       r.Neighbor.MAC,
				})
				f.NeighborState = strongerState(f.NeighborState, r.Neighbor.State)
				if r.Neighbor.Router {
					f.RouterFlag = true
				}
				f.addEvidence(evidenceLine{
					Collector:    collectorFor(r.Source),
					EvidenceType: "neighbor",
					Raw:          fmt.Sprintf("%s dev %s lladdr %s %s", r.Neighbor.Address, r.Neighbor.Interface, r.Neighbor.MAC, r.Neighbor.State),
					ObservedAt:   nonzero(r.ObservedAt, at),
				})
			}
		case r.Attributes["kind"] == "host_identity":
			// The machine Lanory runs on described itself: hostname, board model
			// and firmware. Used to name the router device.
			b.host = &hostFacts{
				Hostname:     r.Attributes["hostname"],
				Model:        r.Attributes["model"],
				Manufacturer: r.Attributes["manufacturer"],
				Firmware:     r.Attributes["firmware"],
			}
		case r.FDBEntry != nil:
			b.fdb = append(b.fdb, *r.FDBEntry)
			if r.FDBEntry.MAC != "" {
				f := b.mac(r.FDBEntry.MAC, r.Source, r.ObservedAt)
				f.Ports = append(f.Ports, macPort{
					Kind:      model.EdgeTypeObservedMACPort,
					Bridge:    r.FDBEntry.Bridge,
					Port:      r.FDBEntry.Port,
					VLANID:    r.FDBEntry.VLANID,
					EntryType: r.FDBEntry.EntryType,
					Source:    r.Source,
					Observed:  nonzero(r.ObservedAt, at),
				})
				f.addEvidence(evidenceLine{
					Collector:    model.CollectorBridgeFDB,
					EvidenceType: "fdb",
					Raw:          fmt.Sprintf("%s dev %s master %s %s", r.FDBEntry.MAC, r.FDBEntry.Port, r.FDBEntry.Bridge, r.FDBEntry.EntryType),
					ObservedAt:   nonzero(r.ObservedAt, at),
				})
			}
		case r.Lease != nil:
			b.leases = append(b.leases, *r.Lease)
			if r.Lease.MAC != "" {
				f := b.mac(r.Lease.MAC, r.Source, r.ObservedAt)
				f.Lease = r.Lease
				if r.Lease.Hostname != "" {
					f.Hostname = r.Lease.Hostname
					f.HostnameSource = r.Source
				}
				if r.Lease.ClientID != "" {
					f.ClientID = r.Lease.ClientID
				}
				f.addAddress(discovery.AddressObservation{
					Address: r.Lease.Address,
					Family:  model.AddressFamilyIPv4,
					MAC:     r.Lease.MAC,
				})
				f.addEvidence(evidenceLine{
					Collector:    model.CollectorDHCP,
					EvidenceType: "lease",
					Raw:          fmt.Sprintf("%s %s %s", r.Lease.MAC, r.Lease.Address, r.Lease.Hostname),
					ObservedAt:   nonzero(r.ObservedAt, at),
				})
			}
		case r.Link != nil:
			b.links = append(b.links, *r.Link)
			b.addLocalLink(r)
		default:
			b.generic = append(b.generic, r)
			if host := r.Attributes["hostname"]; host != "" {
				if mac := r.Attributes["mac"]; mac != "" {
					f := b.mac(mac, r.Source, r.ObservedAt)
					f.Hostname, f.HostnameSource = host, r.Source
				}
			}
		}
	}
	// A reservation can name a MAC already observed this round. It cannot
	// create a device, override a lease, move a port or refresh last_seen.
	for _, hint := range names {
		mac := database.CanonicalizeMAC(hint.Attributes["mac"])
		if f := b.byMAC[mac]; f != nil && f.Hostname == "" {
			f.Hostname, f.HostnameSource = hint.Attributes["hostname"], model.SourceUCI
			f.addEvidence(evidenceLine{Collector: model.CollectorOpenWRT, EvidenceType: "static_hostname",
				Raw: fmt.Sprintf("uci dhcp host %s %q", mac, f.Hostname), ObservedAt: hint.ObservedAt})
		}
	}
	return b
}

// mac returns the facts for a MAC, creating them on first use.
//
// The key is the canonical 12-hex-digit form so the batch agrees with the
// database's own MAC normalisation and with the local-interface filter. Using
// the colon separated spelling would silently fail every such comparison.
// ip returns the facts bucket for an address, creating it on first sight.
func (b *observationBatch) ip(address string, src model.DiscoverySource, at time.Time) *ipFacts {
	key := strings.ToLower(strings.TrimSpace(address))
	f, ok := b.byIP[key]
	if !ok {
		f = &ipFacts{Address: address, Sources: map[model.DiscoverySource]bool{}}
		b.byIP[key] = f
	}
	f.Sources[src] = true
	if at.After(f.LastSeen) {
		f.LastSeen = at
	}
	return f
}

// addNeighbor records one neighbour observation against the address.
func (f *ipFacts) addNeighbor(n discovery.NeighborObservation) {
	if f.Family == "" {
		f.Family = n.Family
	}
	if f.Family == "" {
		if strings.Contains(n.Address, ":") {
			f.Family = model.AddressFamilyIPv6
		} else {
			f.Family = model.AddressFamilyIPv4
		}
	}
	if f.Interface == "" {
		f.Interface = n.Interface
	}
	f.Evidence = append(f.Evidence, evidenceLine{
		Collector:    "scan",
		EvidenceType: "reachability",
		Raw:          fmt.Sprintf("%s reachable from the Lanory host (no MAC observed)", n.Address),
		ObservedAt:   f.LastSeen,
	})
}

// isPositiveNeighborState reports whether a neighbour state is evidence that a
// host exists at the address.
//
// REACHABLE, DELAY, PROBE, STALE and PERMANENT all mean the kernel had (or still
// has) a resolved entry, so a host was there. FAILED and INCOMPLETE mean
// resolution did not succeed and prove nothing.
func isPositiveNeighborState(s model.NeighborState) bool {
	switch s {
	case model.NeighborReachable, model.NeighborStale, model.NeighborDelay,
		model.NeighborProbe, model.NeighborPermanent, model.NeighborNone:
		return true
	}
	return false
}

// sortedIPs returns the observed addresses in a stable order.
func (b *observationBatch) sortedIPs() []string {
	out := make([]string, 0, len(b.byIP))
	for addr := range b.byIP {
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

func (b *observationBatch) mac(mac string, src model.DiscoverySource, at time.Time) *macFacts {
	key := database.CanonicalizeMAC(mac)
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(mac))
	}
	f, ok := b.byMAC[key]
	if !ok {
		f = &macFacts{MAC: key, Sources: map[model.DiscoverySource]bool{}}
		b.byMAC[key] = f
	}
	f.Sources[src] = true
	if at.After(f.LastSeen) {
		f.LastSeen = at
	}
	return f
}

func (f *macFacts) addAddress(a discovery.AddressObservation) {
	for _, existing := range f.Addresses {
		if existing.Address == a.Address {
			return
		}
	}
	f.Addresses = append(f.Addresses, a)
}

func (f *macFacts) addEvidence(e evidenceLine) {
	f.Evidence = append(f.Evidence, e)
}

// sortedMACs returns the MACs in a stable order.
func (b *observationBatch) sortedMACs() []string {
	out := make([]string, 0, len(b.byMAC))
	for mac := range b.byMAC {
		out = append(out, mac)
	}
	sort.Strings(out)
	return out
}

// strongerState keeps the more informative of two neighbour states.
//
// "Informative" means further from "we know nothing": REACHABLE beats STALE
// beats FAILED, and NONE is never an improvement. The point is that a device
// seen both REACHABLE (on IPv4) and STALE (on IPv6) is reachable.
func strongerState(a, b model.NeighborState) model.NeighborState {
	rank := func(s model.NeighborState) int {
		switch s {
		case model.NeighborReachable, model.NeighborPermanent:
			return 4
		case model.NeighborDelay, model.NeighborProbe:
			return 3
		case model.NeighborStale:
			return 2
		case model.NeighborFailed:
			return 1
		case model.NeighborIncomplete:
			return 0
		}
		return -1
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func collectorFor(src model.DiscoverySource) string {
	switch src {
	case model.SourceARP:
		return model.CollectorARP
	case model.SourceNDP:
		return model.CollectorNDP
	case model.SourceDHCP:
		return model.CollectorDHCP
	case model.SourceBridgeFDB:
		return model.CollectorBridgeFDB
	case model.SourceLLDP:
		return model.CollectorLLDP
	case model.SourceMDNS:
		return model.CollectorMDNS
	case model.SourceOpenWRT, model.SourceUCI, model.SourceUBUS:
		return model.CollectorOpenWRT
	}
	return string(src)
}

func nonzero(t, fallback time.Time) time.Time {
	if t.IsZero() {
		return fallback
	}
	return t
}
