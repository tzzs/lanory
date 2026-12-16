package topology

import (
	"fmt"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/parsers"
	"github.com/lanory/lanory/internal/model"
)

// The edge label is user-editable. Compare stable endpoint identities instead.
type edgeObservation struct {
	source, target, iface string
	kind                  model.EdgeType
}

// addLocalLink only processes sources that observed a link on THIS host.
// An AP API or another agent cannot establish a local router interface.
func (b *observationBatch) addLocalLink(r discovery.Result) {
	link := r.Link
	if link.Interface == "" {
		return
	}
	mac := parsers.StationMAC(link.RemoteMAC)
	if mac == "" {
		return
	}
	at := nonzero(r.ObservedAt, b.at)
	p := macPort{Kind: link.LinkType, Port: link.Interface, Source: r.Source, Observed: at}
	switch {
	case r.Source == model.SourceLLDP && link.LinkType == model.EdgeTypePhysicalLink:
		f := b.mac(mac, r.Source, at)
		if host := link.Extra["system_name"]; host != "" {
			f.Hostname, f.HostnameSource = host, model.SourceLLDP
		}
		f.Vendor = link.Extra["manufacturer"]
		// A multi-function router/AP may be a bridge too. Only suggest
		// switch when the sole enabled capability is bridging.
		if link.Extra["capabilities"] == "bridge" {
			f.Hint = model.DeviceTypeSwitch
		}
		p.Raw = fmt.Sprintf("dev %s chassis %s port %q system %q enabled %q", link.Interface, mac, link.Extra["port_id"], link.Extra["system_name"], link.Extra["capabilities"])
	case r.Source == model.SourceWireless && link.LinkType == model.EdgeTypeWirelessAssoc:
		p.Raw = fmt.Sprintf("hostapd.%s %s assoc=true freq=%s MHz", link.Interface, mac, link.Extra["frequency_mhz"])
		if signal := link.Extra["signal_dbm"]; signal != "" {
			p.Raw += " signal=" + signal + " dBm"
		}
	default:
		return
	}
	f := b.mac(mac, r.Source, at)
	f.Ports = append(f.Ports, p)
	f.addEvidence(evidenceLine{Collector: collectorFor(r.Source), EvidenceType: string(p.Kind), Raw: p.Raw, ObservedAt: at})
}
