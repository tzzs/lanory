// Package lldp reads the local lldpd neighbour table. Chassis identifiers
// and remote port labels are peer advertisements, separate from the local
// interface on which the advertisement was received.
package lldp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/parsers"
	"github.com/lanory/lanory/internal/model"
)

const cmdLLDPCli = "lldpcli"

// commandTimeout bounds one lldpcli invocation.
const commandTimeout = 4 * time.Second

// Collector reads LLDP neighbours.
type Collector struct {
	*discovery.BaseCollector

	// lldpPath overrides the lldpcli output with a fixture file.
	lldpPath string

	// now returns the current time; overridden in tests.
	now func() time.Time
}

// Compile-time proof that the collector satisfies the shared contract.
var _ discovery.Collector = (*Collector)(nil)

// New returns an LLDP collector using the live system command.
func New() *Collector {
	c := &Collector{now: time.Now}
	c.BaseCollector = discovery.NewBaseCollector(
		model.CollectorLLDP,
		"LLDP neighbours: confirmed adjacent devices and their ports",
		false, // support is probed in Supported()
		discovery.CapLinks, discovery.CapMAC, discovery.CapVendor,
	)
	return c
}

// NewWithPath builds a collector that reads its LLDP dump from a file. It is
// the seam the fixture tests use.
func NewWithPath(path string) *Collector {
	c := New()
	c.lldpPath = path
	c.SetSupported(true)
	return c
}

// Supported checks for the reader. Failure to reach lldpd is reported at collection time.
func (c *Collector) Supported() bool {
	if c.lldpPath != "" {
		return true
	}
	return discovery.LookPath(cmdLLDPCli)
}

// Sources reports which input the collector will use.
func (c *Collector) Sources() []string {
	if c.lldpPath != "" {
		return []string{"file:" + c.lldpPath}
	}
	return []string{"lldpcli -f json show neighbors details"}
}

// Collect returns the advertised identity and link for each LLDP neighbour.
//
// A neighbour with no chassis ID or no port is still reported: the local
// interface it was seen on is itself useful information.
func (c *Collector) Collect(ctx context.Context) ([]discovery.Result, error) {
	now := c.now()
	if !c.Supported() {
		return discovery.EmptyResults(), nil
	}

	data, err := c.readLLDP(ctx)
	if err != nil {
		return nil, discovery.CollectError(c.Name(), err)
	}
	neighbours, perr := ParseLLDPJSON(data)
	if perr != nil {
		return nil, discovery.CollectError(c.Name(), perr)
	}

	out := discovery.EmptyResults()
	for _, n := range neighbours {
		if n.ChassisMAC == "" && n.ChassisID == "" && n.PortID == "" {
			continue
		}
		r := discovery.NewResult(discovery.ResultGeneric, model.SourceLLDP, now)
		r.Attributes = map[string]string{
			"interface":  n.Interface,
			"chassis_id": n.ChassisID,
			"port_id":    n.PortID,
			"port_desc":  n.PortDescription,
			"name":       n.SystemName,
			"vendor":     n.Manufacturer,
		}
		if n.ChassisMAC != "" {
			r.Attributes["chassis_mac"] = n.ChassisMAC
		}
		out = append(out, *r)

		// Only the topology engine can match this peer to a local port.
		link := &discovery.LinkObservation{
			RemoteMAC:  n.ChassisMAC,
			Interface:  n.Interface,
			LinkType:   model.EdgeTypePhysicalLink,
			Confidence: discovery.ConfidenceLLDP,
			Extra: map[string]string{
				"chassis_id":   n.ChassisID,
				"system_name":  n.SystemName,
				"manufacturer": n.Manufacturer,
				"port_desc":    n.PortDescription,
				"port_id":      n.PortID,
				"capabilities": strings.Join(n.Capabilities, ","),
			},
		}
		out = append(out, discovery.Result{Kind: discovery.ResultLink, Source: model.SourceLLDP, ObservedAt: now, Link: link})
	}
	return out, nil
}

// readLLDP returns the raw lldpcli output.
func (c *Collector) readLLDP(ctx context.Context) ([]byte, error) {
	if c.lldpPath != "" {
		data, ok, err := discovery.ReadFileCapped(c.lldpPath, 0)
		if err != nil {
			return nil, fmt.Errorf("lldp: read %s: %w", c.lldpPath, err)
		}
		if !ok {
			return nil, discovery.ErrNotSupported
		}
		return data, nil
	}
	return discovery.RunCommand(ctx, discovery.ExecConfig{Timeout: commandTimeout},
		cmdLLDPCli, "-f", "json", "show", "neighbors", "details")
}

// Neighbour is one LLDP neighbour entry.
type Neighbour struct {
	// Interface is the local interface the neighbour was seen on.
	Interface string
	// ChassisID is the raw chassis identifier.
	ChassisID string
	// ChassisMAC is the chassis MAC when the chassis id is a MAC.
	ChassisMAC string
	// PortID is the neighbour's port identifier.
	PortID string
	// PortDescription is the neighbour's port description.
	PortDescription string
	// SystemName is the neighbour's advertised name.
	SystemName string
	// Manufacturer is the neighbour's advertised manufacturer.
	Manufacturer string
	// Capabilities are the enabled functions advertised by the chassis.
	Capabilities []string
}

type identifier struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type capability struct {
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
}

type chassis struct {
	ID           identifier            `json:"id"`
	Name         string                `json:"name"`
	Manufacturer string                `json:"manufacturer"`
	Capabilities oneOrMany[capability] `json:"capability"`
}

type port struct {
	ID    identifier `json:"id"`
	Descr string     `json:"descr"`
}

type peer struct {
	Via     string          `json:"via"`
	Chassis json.RawMessage `json:"chassis"`
	Port    oneOrMany[port] `json:"port"`
}

// lldpcli -f json collapses single-element lists into objects.
type oneOrMany[T any] []T

// UnmarshalJSON normalizes a singleton or array from the lldpcli JSON writer.
func (v *oneOrMany[T]) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '[' {
		return json.Unmarshal(data, (*[]T)(v))
	}
	var item T
	if err := json.Unmarshal(data, &item); err != nil {
		return err
	}
	*v = []T{item}
	return nil
}

// ParseLLDPJSON accepts lldpcli's interface and chassis name maps as well as
// older snapshots keyed by interface directly under lldp.
func ParseLLDPJSON(data []byte) ([]Neighbour, error) {
	var root struct {
		LLDP map[string]json.RawMessage `json:"lldp"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("lldp: parse json: %w", err)
	}
	if root.LLDP == nil {
		return nil, fmt.Errorf("lldp: missing neighbour table")
	}
	var out []Neighbour
	if raw, ok := root.LLDP["interface"]; ok {
		var tables oneOrMany[map[string]oneOrMany[peer]]
		if err := json.Unmarshal(raw, &tables); err != nil {
			return nil, err
		}
		for _, table := range tables {
			if table == nil {
				return nil, fmt.Errorf("lldp: missing interface table")
			}
			for _, iface := range slices.Sorted(maps.Keys(table)) {
				for _, entry := range table[iface] {
					if err := entry.appendTo(&out, iface); err != nil {
						return nil, err
					}
				}
			}
		}
		return out, nil
	}
	for _, iface := range slices.Sorted(maps.Keys(root.LLDP)) {
		var legacy struct {
			Interface map[string]peer `json:"interface"`
		}
		if err := json.Unmarshal(root.LLDP[iface], &legacy); err != nil {
			return nil, err
		}
		if legacy.Interface == nil {
			return nil, fmt.Errorf("lldp: unrecognised neighbour table")
		}
		for _, key := range slices.Sorted(maps.Keys(legacy.Interface)) {
			if err := legacy.Interface[key].appendTo(&out, iface); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (entry peer) appendTo(out *[]Neighbour, iface string) error {
	if entry.Via != "" && !strings.EqualFold(entry.Via, "LLDP") {
		return nil
	}
	if strings.TrimSpace(iface) == "" || len(entry.Chassis) == 0 || len(entry.Port) != 1 || strings.TrimSpace(entry.Port[0].ID.Value) == "" {
		return fmt.Errorf("lldp: incomplete neighbour entry")
	}
	var ch chassis
	var values oneOrMany[chassis]
	if err := json.Unmarshal(entry.Chassis, &values); err != nil {
		return err
	}
	if len(values) != 1 {
		return fmt.Errorf("lldp: expected one chassis")
	}
	ch = values[0]
	if ch.ID.Value == "" && entry.Chassis[0] == '{' {
		var named map[string]chassis
		if err := json.Unmarshal(entry.Chassis, &named); err != nil {
			return err
		}
		// Multiple chassis without a port mapping would be ambiguous.
		if len(named) != 1 {
			return fmt.Errorf("lldp: ambiguous chassis map")
		}
		for name, info := range named {
			ch = info
			if ch.Name == "" {
				ch.Name = name
			}
		}
	}
	if strings.TrimSpace(ch.ID.Value) == "" {
		return fmt.Errorf("lldp: missing chassis identifier")
	}
	n := Neighbour{Interface: iface, ChassisID: ch.ID.Value, SystemName: ch.Name, Manufacturer: ch.Manufacturer}
	if strings.EqualFold(ch.ID.Type, "mac") {
		n.ChassisMAC = parsers.StationMAC(ch.ID.Value)
		if n.ChassisMAC == "" {
			return fmt.Errorf("lldp: malformed chassis MAC")
		}
	}
	for _, cap := range ch.Capabilities {
		if cap.Enabled {
			n.Capabilities = append(n.Capabilities, strings.ToLower(cap.Type))
		}
	}
	slices.Sort(n.Capabilities)
	n.PortID = entry.Port[0].ID.Value
	n.PortDescription = entry.Port[0].Descr
	*out = append(*out, n)
	return nil
}
