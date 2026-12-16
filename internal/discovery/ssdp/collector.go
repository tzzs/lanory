// Package ssdp listens for unsolicited LAN advertisements. It never sends an
// M-SEARCH, follows a LOCATION URL, or uses a claimed address as the sender.
package ssdp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"net/textproto"
	"os"
	"strings"
	"time"

	"golang.org/x/net/ipv4"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

const (
	group      = "239.255.255.250"
	port       = 1900
	maxPacket  = 8192
	maxPackets = 512
	window     = 4 * time.Second
)

type receiver interface {
	ReadFrom([]byte) (int, *ipv4.ControlMessage, net.Addr, error)
	SetReadDeadline(time.Time) error
	Close() error
}

// Collector samples an explicitly selected local IPv4 interface.
type Collector struct {
	*discovery.BaseCollector
	lookup func() (*net.Interface, []netip.Prefix)
	listen func(*net.Interface) (receiver, error)
}

// New builds a receive-only collector. An unavailable interface never falls
// back to the default route, which on routers would usually be the WAN.
func New(ifname string) *Collector {
	return &Collector{
		BaseCollector: discovery.NewBaseCollector(model.CollectorSSDP,
			"SSDP service advertisements on "+ifname, false, discovery.CapIPv4),
		lookup: func() (*net.Interface, []netip.Prefix) {
			iface, err := net.InterfaceByName(ifname)
			if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 || iface.Flags&net.FlagLoopback != 0 {
				return nil, nil
			}
			addrs, err := iface.Addrs()
			if err != nil {
				return nil, nil
			}
			var prefixes []netip.Prefix
			for _, a := range addrs {
				if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && p.Bits() > 0 {
					prefixes = append(prefixes, p)
				}
			}
			return iface, prefixes
		},
		listen: listen,
	}
}

func listen(iface *net.Interface) (receiver, error) {
	conn, err := net.ListenMulticastUDP("udp4", iface, &net.UDPAddr{IP: net.ParseIP(group), Port: port})
	if err != nil {
		return nil, err
	}
	pc := ipv4.NewPacketConn(conn)
	// Some platforms also deliver datagrams for groups joined on other
	// interfaces. Insist on packet metadata to distinguish them.
	if err := pc.SetControlMessage(ipv4.FlagInterface|ipv4.FlagDst, true); err != nil {
		pc.Close()
		return nil, err
	}
	return pc, nil
}

// Supported reports whether the selected LAN has usable IPv4 configuration.
func (c *Collector) Supported() bool {
	iface, prefixes := c.lookup()
	return iface != nil && len(prefixes) > 0
}

// Collect listens for a bounded interval and coalesces repeated notifications.
func (c *Collector) Collect(ctx context.Context) ([]discovery.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	iface, prefixes := c.lookup()
	if iface == nil || len(prefixes) == 0 {
		return discovery.EmptyResults(), nil
	}
	conn, err := c.listen(iface)
	if err != nil {
		return nil, discovery.CollectError(c.Name(), err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(window)); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stop()
	out := discovery.EmptyResults()
	seen := map[string]bool{}
	buf := make([]byte, maxPacket+1)
	for range maxPackets {
		n, cm, addr, err := conn.ReadFrom(buf)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
		if err != nil {
			return nil, discovery.CollectError(c.Name(), err)
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok || n > maxPacket || cm == nil || cm.IfIndex != iface.Index || cm.Dst.String() != group {
			continue
		}
		ip := udp.AddrPort().Addr().Unmap()
		if !localSender(ip, prefixes) {
			continue
		}
		service := announcement(buf[:n])
		key := ip.String() + "|" + service
		if service == "" || seen[key] {
			continue
		}
		seen[key] = true
		r := discovery.NewResult(discovery.ResultAddress, model.SourceSSDP, time.Now().UTC())
		r.Address = &discovery.AddressObservation{Address: ip.String(), Family: model.AddressFamilyIPv4, Interface: iface.Name}
		r.Attributes = map[string]string{"service": service}
		out = append(out, *r)
	}
	return out, nil
}

func localSender(ip netip.Addr, prefixes []netip.Prefix) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	local := false
	for _, p := range prefixes {
		if ip == p.Addr() {
			return false
		}
		if !p.Contains(ip) {
			continue
		}
		if p.Bits() <= 30 && (ip == p.Masked().Addr() || !p.Contains(ip.Next())) {
			continue
		}
		local = true
	}
	return local
}

// Only retain the advertised type. URLs, identifiers and SERVER strings are
// both untrusted and unnecessary for attributing a service to an address.
func announcement(data []byte) string {
	if len(data) > maxPacket {
		return ""
	}
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(data)))
	start, err := r.ReadLine()
	if err != nil || start != "NOTIFY * HTTP/1.1" {
		return ""
	}
	h, err := r.ReadMIMEHeader()
	if err != nil || h.Get("Host") != group+":1900" || !strings.EqualFold(h.Get("Nts"), "ssdp:alive") || !strings.HasPrefix(strings.ToLower(h.Get("Usn")), "uuid:") {
		return ""
	}
	for _, k := range []string{"Host", "Nts", "Nt", "Usn"} {
		if len(h.Values(k)) != 1 {
			return ""
		}
	}
	nt := h.Get("Nt")
	if nt == "upnp:rootdevice" {
		return nt
	}
	if len(nt) > 200 || !strings.HasPrefix(nt, "urn:") || (!strings.Contains(nt, ":device:") && !strings.Contains(nt, ":service:")) {
		return ""
	}
	for _, r := range nt {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(":.-_", r) {
			continue
		}
		return ""
	}
	return nt
}
