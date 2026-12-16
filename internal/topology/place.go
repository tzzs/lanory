package topology

import (
	"sort"
	"strings"

	"github.com/lanory/lanory/internal/model"
)

// assignParents decides where every device node hangs in the tree.
//
// The decision ladder, strongest evidence first:
//
//  1. A user-defined, locked or confirmed relation.
//  2. A current physical neighbour or local wireless association.
//  3. An observed MAC behind a bridge port.
//  4. A logical_network edge — the device hangs under the network node it shares
//     an address with. This is the weakest relation and is marked unverified
//     unless a stronger edge corroborates it.
//
// The critical rule: when several devices are observed behind the SAME bridge
// port and no known intermediate device explains the sharing, they are grouped
// under an unresolved-segment node. The engine does not create a switch or an
// access point to make the tree look tidy — that would be a fabricated device
// the user then has to delete.
//
// Every parent value stored here is a NODE ID ("dev-…", "net-…", "seg-…"), never
// a raw device ID. Mixing the two is the classic way to end up with a tree where
// nothing is a child of anything.
func assignParents(idx *nodeIndex, devices []model.Device, interfaces []model.NetworkInterface, edges []Edge) {
	byID := map[string]*model.Device{}
	for i := range devices {
		byID[devices[i].ID] = &devices[i]
	}

	ifaceByID := map[string]model.NetworkInterface{}
	portsByName := map[string]model.NetworkInterface{}
	// bridges maps a bridge name to the device that owns it.
	bridgeOwner := map[string]string{}
	for _, iface := range interfaces {
		ifaceByID[iface.ID] = iface
		if iface.BridgeID != "" {
			if cp := portsByName[iface.Name]; cp.ID == "" {
				portsByName[iface.Name] = iface
			}
			if _, ok := bridgeOwner[iface.BridgeID]; !ok {
				bridgeOwner[iface.BridgeID] = iface.DeviceID
			}
		}
		if iface.Type == model.InterfaceTypeBridge {
			if _, ok := bridgeOwner[iface.Name]; !ok {
				bridgeOwner[iface.Name] = iface.DeviceID
			}
		}
	}

	// The bridge a port belongs to, or "" when unknown.
	bridgeOf := func(port string) string {
		if iface, ok := portsByName[port]; ok && iface.BridgeID != "" {
			return iface.BridgeID
		}
		return ""
	}

	// Port observations: which device was learned on which (bridge, port).
	type portObs struct {
		bridge string
		port   string
		devID  string
		conf   float64
	}
	var obs []portObs
	seenObs := map[string]bool{}
	for _, e := range edges {
		if e.Type != model.EdgeTypeObservedMACPort || e.Status == model.EdgeStatusUnverified && e.DiscoverySource == model.SourceBridgeFDB {
			continue
		}
		// The relation may be stored in either direction; the device is the
		// endpoint that is a known device and is NOT the bridge owner.
		srcDev := strings.TrimPrefix(e.Source, "dev-")
		dstDev := strings.TrimPrefix(e.Target, "dev-")

		port := e.Port
		if port == "" {
			port = e.Label
		}
		bridge := e.Bridge
		if iface, ok := ifaceByID[e.SourceInterfaceID]; ok {
			if port == "" {
				port = iface.Name
			}
			if bridge == "" && iface.BridgeID != "" {
				bridge = iface.BridgeID
			}
		}
		if bridge == "" && port != "" {
			bridge = bridgeOf(port)
		}

		// Pick the device side: the endpoint that is not the bridge owner.
		devID := ""
		owner := bridgeOwner[bridge]
		switch {
		case srcDev != "" && srcDev != owner:
			devID = srcDev
		case dstDev != "" && dstDev != owner:
			devID = dstDev
		case dstDev != "":
			devID = dstDev
		default:
			devID = srcDev
		}
		if devID == "" {
			continue
		}
		key := devID + "|" + bridge + "|" + port
		if seenObs[key] {
			continue
		}
		seenObs[key] = true
		obs = append(obs, portObs{bridge: bridge, port: port, devID: devID, conf: e.Confidence})
	}

	parent := map[string]string{}   // device ID -> parent node ID
	reason := map[string]string{}   // device ID -> explanation
	unverified := map[string]bool{} // device ID -> placement is weak

	// 1. Port observations place a device under the bridge owner.
	for _, o := range obs {
		owner := bridgeOwner[o.bridge]
		if owner == "" || owner == o.devID {
			continue
		}
		parentNode := deviceNodeID(owner)
		if existing, ok := parent[o.devID]; ok && existing != parentNode {
			// Two ports claim the same device. The first placement stands; the
			// conflict is recorded so the evidence panel can explain it.
			reason[o.devID] += "; conflicting port observations"
			unverified[o.devID] = true
			continue
		}
		parent[o.devID] = parentNode
		if o.port != "" {
			reason[o.devID] = "observed on port " + o.port + " of " + deviceDisplay(byID[owner], owner)
		} else {
			reason[o.devID] = "observed behind " + deviceDisplay(byID[owner], owner)
		}
		unverified[o.devID] = o.conf < ConfidenceFDB
	}

	// Keep explicit associations out of ambiguous FDB groups. A user
	// placement wins regardless of the order in which edges were loaded.
	explicit := map[string]bool{}
	manual := map[string]bool{}
	adjacent := map[string][]string{}
	for _, e := range edges {
		srcDev := strings.TrimPrefix(e.Source, "dev-")
		dstDev := strings.TrimPrefix(e.Target, "dev-")
		if byID[srcDev] == nil || byID[dstDev] == nil || srcDev == dstDev {
			continue
		}
		switch {
		case e.Type == model.EdgeTypeUserDefined || e.UserConfirmed || e.Locked:
			manual[dstDev] = true
			reason[dstDev] = "user confirmed relation"
		case (e.Type == model.EdgeTypePhysicalLink || e.Type == model.EdgeTypeWirelessAssoc) && !e.Unverified:
			if e.Type == model.EdgeTypePhysicalLink && e.DiscoverySource == model.SourceLLDP {
				if iface, ok := ifaceByID[e.SourceInterfaceID]; ok && iface.DeviceID == srcDev && iface.BridgeID != "" {
					key := iface.BridgeID + "/" + iface.Name
					adjacent[key] = append(adjacent[key], dstDev)
				}
			}
			if manual[dstDev] {
				continue
			}
			reason[dstDev] = string(e.Type)
		default:
			continue
		}
		explicit[dstDev] = true
		parent[dstDev] = deviceNodeID(srcDev)
		unverified[dstDev] = false
	}

	// 3. Logical network membership, for devices that have no placement yet.
	for _, e := range edges {
		if e.Type != model.EdgeTypeLogicalNetwork {
			continue
		}
		var devID, netName string
		if strings.HasPrefix(e.Source, "dev-") {
			devID = strings.TrimPrefix(e.Source, "dev-")
			netName = strings.TrimPrefix(e.Target, "net-")
		} else {
			devID = strings.TrimPrefix(e.Target, "dev-")
			netName = strings.TrimPrefix(e.Source, "net-")
		}
		if devID == "" || netName == "" {
			continue
		}
		if _, ok := parent[devID]; ok {
			continue
		}
		if idx.get(networkNodeID(netName)) == nil {
			continue
		}
		parent[devID] = networkNodeID(netName)
		reason[devID] = "shares the " + netName + " subnet"
		unverified[devID] = true
	}

	// 4. Apply the placements.
	for devID, parentNode := range parent {
		node := idx.get(deviceNodeID(devID))
		if node == nil || node.Parent != "" {
			continue
		}
		node.Parent = parentNode
		node.Unverified = unverified[devID]
		if node.Reason == "" {
			node.Reason = reason[devID]
		}
	}

	// 5. Group devices that share a port with no known intermediate.
	byPort := map[string][]string{}
	for _, o := range obs {
		if o.port == "" || explicit[o.devID] {
			continue
		}
		key := o.bridge + "/" + o.port
		byPort[key] = append(byPort[key], o.devID)
	}
	// A switch may advertise LLDP without having sent ordinary traffic.
	// Use only a unique adjacent switch on this exact interface for grouping.
	// The underlying observations stay router FDB edges, never switch ports.
	for key, ids := range adjacent {
		if len(ids) != 1 || manual[ids[0]] || byID[ids[0]].Type != model.DeviceTypeSwitch {
			continue
		}
		// Never move a directly observed peer into an unresolved segment
		// when other switch-like devices also occur in the FDB.
		ambiguous := false
		for _, id := range byPort[key] {
			if d := byID[id]; d != nil && isSwitchLike(d) {
				ambiguous = true
				break
			}
		}
		if !ambiguous {
			byPort[key] = append(byPort[key], ids[0])
		}
	}
	for _, seg := range groupUnresolved(idx, byPort, byID, bridgeOwner) {
		idx.add(seg)
	}
}

// deviceDisplay returns a human readable name for the evidence panel.
func deviceDisplay(d *model.Device, fallback string) string {
	if d != nil && d.Name != "" {
		return d.Name
	}
	return fallback
}

// groupUnresolved finds the ports where several devices were observed and no
// known intermediate device accounts for them, and creates a segment node for
// each.
//
// "Known intermediate" means a device the engine has a record of and whose type
// explains a fan-out: a switch, an access point, a mesh node or a router. When
// one of the devices on the port is switch-like, the others hang under it and
// no segment is created. Everything else becomes a segment, which the UI labels
// "Unresolved network segment" instead of inventing hardware.
func groupUnresolved(
	idx *nodeIndex,
	byPort map[string][]string,
	byID map[string]*model.Device,
	bridgeOwner map[string]string,
) []Node {
	var out []Node

	keys := make([]string, 0, len(byPort))
	for k := range byPort {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		devIDs := byPort[key]
		if len(devIDs) < 2 {
			continue
		}
		// A switch-like device explains the fan-out only when there is positive
		// evidence that it sits on THIS port: the bridge learned its MAC here,
		// so it is one of devIDs. A switch known to exist elsewhere says
		// nothing about this port.
		//
		// When more than one switch-like device is on the port the engine
		// cannot tell which one hosts the others, so it declines to guess and
		// the segment stands. There is exactly one place that decides this,
		// switchOnPort, so the rule cannot drift between call sites.
		known := switchOnPort(byID, byPort, key)
		if len(known) > 0 {
			// A known switch or AP on this port explains the fan-out.
			for _, id := range devIDs {
				if id == known[0] {
					continue
				}
				node := idx.get(deviceNodeID(id))
				if node != nil {
					node.Parent = deviceNodeID(known[0])
					node.Reason = "behind the known " + string(byID[known[0]].Type) + " " + deviceDisplay(byID[known[0]], known[0])
					node.Unverified = false
				}
			}
			continue
		}

		bridge, port := splitPortKey(key)
		if port == "" {
			continue
		}
		segID := segmentNodeID(bridge, port)
		if idx.get(segID) != nil {
			continue
		}
		owner := bridgeOwner[bridge]
		if owner == "" {
			continue
		}

		seg := Node{
			ID:              segID,
			Kind:            NodeKindSegment,
			Parent:          deviceNodeID(owner),
			State:           model.StateUnknown,
			StateReason:     "unknown intermediate device",
			StateReasonCode: &model.Reason{Code: model.ReasonUnknownIntermediate, Params: map[string]string{}},
			Reason:          "several devices observed behind " + port + "; the intermediate device is not known",
			Unverified:      true,
			Unresolved:      true,
			Bridge:          bridge,
			Port:            port,
		}
		seg.Network = &model.NetworkStatus{
			ID:   segID,
			Name: "Unresolved segment on " + port,
			Role: model.InterfaceRoleUnknown,
		}

		for _, id := range devIDs {
			node := idx.get(deviceNodeID(id))
			if node == nil {
				continue
			}
			node.Parent = segID
			node.Reason = "observed behind " + port + " through a device the engine did not identify"
			node.Unverified = true
			node.Bridge = bridge
			node.Port = port
		}
		out = append(out, seg)
	}
	return out
}

// switchOnPort finds a switch-like device whose OWN port observation names the
// same port as the fan-out being explained.
//
// This is the only acceptable form of "the switch must be in there somewhere":
// the bridge learned the switch's MAC on this very port. A switch known to sit on
// a DIFFERENT port says nothing about this one, and using it would draw a cable
// that does not exist. When there is no such device the caller falls back to an
// unresolved segment, which is the honest answer.
//
// The search is confined to the devices already known to be on this port, so it
// can never reach across the network for a convenient explanation.
func switchOnPort(byID map[string]*model.Device, byPort map[string][]string, key string) []string {
	// More than one switch-like device on the port means we cannot tell which
	// one hosts the others, so no candidate is returned and the segment stands.
	var candidates []string
	for _, id := range byPort[key] {
		if d := byID[id]; d != nil && isSwitchLike(d) {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 1 {
		return candidates
	}
	return nil
}

// isSwitchLike reports whether a device plausibly explains a fan-out on one
// port: a switch, an access point, a mesh node, a router or a firewall.
func isSwitchLike(d *model.Device) bool {
	switch d.Type {
	case model.DeviceTypeRouter:
		// A product name alone cannot establish the attachment point of
		// other clients on this port. A manual placement stays authoritative.
		return d.IsSelf || d.IsManual || d.TypeSource == model.SourceManual
	case model.DeviceTypeSwitch, model.DeviceTypeWirelessAP,
		model.DeviceTypeMeshNode,
		model.DeviceTypeFirewall:
		return true
	}
	return false
}

func splitPortKey(key string) (bridge, port string) {
	parts := strings.SplitN(key, "/", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

// ChildrenOf returns the direct children of a node ID.
func ChildrenOf(graph *Graph, nodeID string) []Node {
	var out []Node
	for _, n := range graph.Nodes {
		if n.Parent == nodeID {
			out = append(out, n)
		}
	}
	return out
}

// Depth returns the distance from the root, or -1 for an unknown node.
func Depth(graph *Graph, nodeID string) int {
	depth := 0
	current := nodeID
	seen := map[string]bool{}
	for {
		if seen[current] {
			return -1 // cycle guard
		}
		seen[current] = true
		node := findNode(graph, current)
		if node == nil || node.Parent == "" {
			return depth
		}
		current = node.Parent
		depth++
		if depth > 64 {
			return -1
		}
	}
}

func findNode(graph *Graph, id string) *Node {
	for i := range graph.Nodes {
		if graph.Nodes[i].ID == id {
			return &graph.Nodes[i]
		}
	}
	return nil
}

// PopulateChildren fills the Children field of every node from the Parent
// links. It is called after every build so the payload always carries a usable
// tree, even for nodes the layout could not place.
func PopulateChildren(graph *Graph) {
	children := map[string][]string{}
	for _, n := range graph.Nodes {
		if n.Parent == "" || n.ID == n.Parent {
			continue
		}
		children[n.Parent] = append(children[n.Parent], n.ID)
	}
	for id := range children {
		sort.Strings(children[id])
	}
	for i := range graph.Nodes {
		graph.Nodes[i].Children = children[graph.Nodes[i].ID]
	}
}
