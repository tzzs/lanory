// Package wireless reads the local OpenWrt hostapd association tables.
package wireless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/discovery/parsers"
	"github.com/lanory/lanory/internal/model"
)

// Collector reads hostapd over the local ubus socket.
type Collector struct {
	*discovery.BaseCollector
	run discovery.CommandRunner
}

// New builds a collector for hosts exposing ubus.
func New() *Collector {
	return &Collector{
		BaseCollector: discovery.NewBaseCollector(model.CollectorWireless,
			"OpenWrt hostapd station associations", discovery.LookPath("ubus"),
			discovery.CapLinks, discovery.CapMAC, discovery.CapSignal),
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return discovery.RunCommand(ctx, discovery.ExecConfig{Timeout: 2 * time.Second}, name, args...)
		},
	}
}

var objectName = regexp.MustCompile(`^hostapd\.[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)

// Collect asks each local AP for its clients. An empty table is a successful
// observation. No hostapd objects or an incomplete read cannot prove absence.
func (c *Collector) Collect(ctx context.Context) ([]discovery.Result, error) {
	if !c.Supported() {
		return discovery.EmptyResults(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	list, err := c.run(ctx, "ubus", "list", "hostapd.*")
	if err != nil {
		return nil, discovery.CollectError(c.Name(), err)
	}
	objects := discovery.Lines(list)
	slices.Sort(objects)
	out := discovery.EmptyResults()
	count := 0
	var failures []error
	for _, obj := range slices.Compact(objects) {
		if !objectName.MatchString(obj) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		count++
		if count > 32 {
			failures = append(failures, errors.New("too many hostapd objects"))
			break
		}
		data, err := c.run(ctx, "ubus", "call", obj, "get_clients")
		if err != nil {
			failures = append(failures, err)
			continue
		}
		rows, err := parseClients(strings.TrimPrefix(obj, "hostapd."), data, time.Now().UTC())
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", obj, err))
			continue
		}
		out = append(out, rows...)
	}
	if count == 0 {
		return nil, discovery.CollectError(c.Name(), discovery.ErrNotSupported)
	}
	return out, discovery.CollectError(c.Name(), errors.Join(failures...))
}

func parseClients(iface string, data []byte, at time.Time) ([]discovery.Result, error) {
	var table struct {
		Frequency int `json:"freq"`
		Clients   map[string]struct {
			Associated bool `json:"assoc"`
			Signal     int  `json:"signal"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, err
	}
	// hostapd also supports wired authentication. Require radio data and
	// association, since authentication alone does not identify a Wi-Fi link.
	if table.Frequency <= 0 || table.Clients == nil {
		return nil, errors.New("missing radio frequency or station table")
	}
	out := discovery.EmptyResults()
	for _, key := range slices.Sorted(maps.Keys(table.Clients)) {
		client := table.Clients[key]
		mac := parsers.StationMAC(key)
		if !client.Associated || mac == "" {
			continue
		}
		attrs := map[string]string{"frequency_mhz": strconv.Itoa(table.Frequency)}
		if client.Signal < 0 && client.Signal >= -127 {
			attrs["signal_dbm"] = strconv.Itoa(client.Signal)
		}
		r := discovery.NewResult(discovery.ResultLink, model.SourceWireless, at)
		r.Link = &discovery.LinkObservation{RemoteMAC: mac, Interface: iface, LinkType: model.EdgeTypeWirelessAssoc, Confidence: discovery.ConfidenceWireless, Extra: attrs}
		out = append(out, *r)
	}
	return out, nil
}
