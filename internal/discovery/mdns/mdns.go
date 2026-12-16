// Package mdns reads resolved Bonjour services from the local Avahi daemon.
// An advertised service supplies a name hint, never a physical path or a MAC.
package mdns

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

const cmdAvahi = "avahi-browse"

// Bound the downstream SQLite work on routers with a busy service cache.
const maxServices = 512

// Stop on cache exhaustion and request raw service names, even if a local
// service type database would translate them to a human-readable label.
var avahiArgs = []string{"-a", "-c", "-r", "-p", "-k"}

// Collector reads mDNS announcements.
type Collector struct {
	*discovery.BaseCollector
	mdnsPath string
	now      func() time.Time
}

var _ discovery.Collector = (*Collector)(nil)

// New returns an mDNS collector using the live system command.
func New() *Collector {
	c := &Collector{now: time.Now}
	c.BaseCollector = discovery.NewBaseCollector(
		model.CollectorMDNS,
		"mDNS/Bonjour announcements: hostnames and service types",
		false, // support is probed in Supported()
		discovery.CapHostname, discovery.CapIPv4, discovery.CapIPv6,
	)
	return c
}

// NewWithPath builds a collector that reads an Avahi dump from a file.
func NewWithPath(path string) *Collector {
	c := New()
	c.mdnsPath = path
	return c
}

// Supported requires a browser that supplies resolved, parseable records.
// A dns-sd -B service-type listing alone contains no addresses.
func (c *Collector) Supported() bool {
	return c.mdnsPath != "" || discovery.LookPath(cmdAvahi)
}

// Sources reports which input the collector will use.
func (c *Collector) Sources() []string {
	if c.mdnsPath != "" {
		return []string{"file:" + c.mdnsPath}
	}
	return []string{cmdAvahi + " " + strings.Join(avahiArgs, " ")}
}

// Collect returns the service, address and logical observation for each
// resolved announcement. TXT contents and service instance names are discarded.
func (c *Collector) Collect(ctx context.Context) ([]discovery.Result, error) {
	if !c.Supported() {
		return discovery.EmptyResults(), nil
	}
	data, err := c.readMDNS(ctx)
	if err != nil {
		return nil, discovery.CollectError(c.Name(), err)
	}
	now := c.now()
	out := discovery.EmptyResults()
	for _, rec := range ParseAvahiBrowse(data) {
		service := discovery.NewResult(discovery.ResultGeneric, model.SourceMDNS, now)
		service.Attributes = map[string]string{
			"hostname": rec.Hostname,
			"service":  rec.Service,
			"address":  rec.Address,
			"port":     strconv.Itoa(rec.Port),
		}
		family := model.AddressFamilyIPv4
		if strings.Contains(rec.Address, ":") {
			family = model.AddressFamilyIPv6
		}
		addr := discovery.NewResult(discovery.ResultAddress, model.SourceMDNS, now)
		addr.Address = &discovery.AddressObservation{
			Address: rec.Address, Family: family, Interface: rec.Interface, Hostname: rec.Hostname,
		}
		addr.Attributes = map[string]string{"service": rec.Service, "port": strconv.Itoa(rec.Port)}
		link := discovery.NewResult(discovery.ResultLink, model.SourceMDNS, now)
		link.Link = &discovery.LinkObservation{
			RemoteIP: rec.Address, Interface: rec.Interface, LinkType: model.EdgeTypeLogicalNetwork,
			Confidence: discovery.ConfidenceMDNS,
			Extra:      map[string]string{"hostname": rec.Hostname, "service": rec.Service},
		}
		out = append(out, *service, *addr, *link)
	}
	return out, nil
}

func (c *Collector) readMDNS(ctx context.Context) ([]byte, error) {
	if c.mdnsPath != "" {
		data, ok, err := discovery.ReadFileCapped(c.mdnsPath, 0)
		if err == nil && !ok {
			return nil, discovery.ErrNotSupported
		}
		return data, err
	}
	return discovery.RunCommand(ctx, discovery.ExecConfig{Timeout: 6 * time.Second}, cmdAvahi, avahiArgs...)
}

// Record is one resolved mDNS service.
type Record struct {
	Interface string
	Hostname  string
	Service   string
	Address   string
	Port      int
}

// ParseAvahiBrowse reads resolved (-r -p) rows. The fourth field is the
// service instance, which may differ from the hostname in the seventh field.
// Older Lanory dumps put the hostname, address and port on the next line.
func ParseAvahiBrowse(data []byte) []Record {
	var out []Record
	seen := make(map[Record]bool)
	var pending []string
	for line := range strings.Lines(string(data)) {
		fields := strings.SplitN(strings.TrimSpace(line), ";", 10)
		if len(pending) != 0 && len(fields) == 3 {
			fields = append(pending, fields...)
		}
		pending = nil
		if fields[0] != "=" {
			continue
		}
		if len(fields) == 6 {
			pending = fields
			continue
		}
		if len(fields) < 9 || fields[1] == "" || fields[1] == "lo" || !strings.EqualFold(fields[5], "local") {
			continue
		}
		host := strings.TrimSuffix(strings.TrimSpace(fields[6]), ".")
		if strings.HasSuffix(strings.ToLower(host), ".local") {
			host = host[:len(host)-len(".local")]
		}
		service := fields[4]
		if host == "" || len(host) > 253 || len(service) > 255 || !strings.HasPrefix(service, "_") ||
			(!strings.HasSuffix(service, "._tcp") && !strings.HasSuffix(service, "._udp")) {
			continue
		}
		addr, err := netip.ParseAddr(fields[7])
		if err != nil || addr.Zone() != "" || addr.Is4In6() || !addr.IsGlobalUnicast() ||
			!(fields[2] == "IPv4" && addr.Is4() || fields[2] == "IPv6" && addr.Is6()) {
			continue
		}
		port, err := strconv.ParseUint(fields[8], 10, 16)
		if err != nil || port == 0 {
			continue
		}
		rec := Record{Interface: fields[1], Hostname: host, Service: service, Address: addr.String(), Port: int(port)}
		if !seen[rec] {
			seen[rec] = true
			out = append(out, rec)
			if len(out) == maxServices {
				break
			}
		}
	}
	return out
}
