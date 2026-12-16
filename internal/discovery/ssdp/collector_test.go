package ssdp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/model"
	"golang.org/x/net/ipv4"
)

type packet struct {
	source string
	index  int
	data   string
}
type replay struct {
	packets  []packet
	closed   bool
	deadline time.Time
}

func (r *replay) SetReadDeadline(t time.Time) error { r.deadline = t; return nil }
func (r *replay) Close() error                      { r.closed = true; return nil }
func (r *replay) ReadFrom(b []byte) (int, *ipv4.ControlMessage, net.Addr, error) {
	if len(r.packets) == 0 {
		return 0, nil, nil, os.ErrDeadlineExceeded
	}
	p := r.packets[0]
	r.packets = r.packets[1:]
	return copy(b, p.data), &ipv4.ControlMessage{IfIndex: p.index, Dst: net.ParseIP(group)}, &net.UDPAddr{IP: net.ParseIP(p.source)}, nil
}

func TestAnnouncements(t *testing.T) {
	fixture, err := os.ReadFile("testdata/notify.txt")
	if err != nil {
		t.Fatal(err)
	}
	notify := strings.ReplaceAll(string(fixture), "\n", "\r\n") + "\r\n"
	reader := &replay{packets: []packet{
		{"192.0.2.116", 3, notify},
		{"192.0.2.116", 3, notify},
		{"192.0.2.117", 2, notify},
		{"192.0.2.1", 3, notify},
		{"192.0.2.255", 3, notify},
		{"198.51.100.1", 3, notify},
		{"192.0.2.12", 3, strings.Replace(notify, "alive", "byebye", 1)},
		{"192.0.2.13", 3, strings.Replace(notify, "NOTIFY", "M-SEARCH", 1)},
		{"192.0.2.14", 3, notify + strings.Repeat(" ", maxPacket)},
		{"192.0.2.15", 3, strings.Replace(notify, "alive", "alive\r\nNTS: ssdp:byebye", 1)},
	}}
	c := New("br-lan")
	c.lookup = func() (*net.Interface, []netip.Prefix) {
		return &net.Interface{Name: "br-lan", Index: 3}, []netip.Prefix{netip.MustParsePrefix("192.0.2.1/24")}
	}
	c.listen = func(*net.Interface) (receiver, error) { return reader, nil }
	out, err := c.Collect(t.Context())
	if err != nil || len(out) != 1 || !reader.closed || reader.deadline.IsZero() {
		t.Fatalf("collect %+v err %v reader %+v", out, err, reader)
	}
	r := out[0]
	if r.Source != model.SourceSSDP || r.Address.Address != "192.0.2.116" || r.Address.Interface != "br-lan" || r.Address.MAC != "" || r.Link != nil || r.ObservedAt.IsZero() {
		t.Fatalf("unexpected observation %+v", r)
	}
	if len(r.Attributes) != 1 || r.Attributes["service"] != "urn:schemas-upnp-org:device:MediaRenderer:1" {
		t.Fatalf("unexpected metadata %v", r.Attributes)
	}
}

func TestUnavailableAndCancelled(t *testing.T) {
	c := New("")
	c.lookup = func() (*net.Interface, []netip.Prefix) { return nil, nil }
	c.listen = func(*net.Interface) (receiver, error) { t.Fatal("unexpected socket"); return nil, nil }
	if c.Supported() {
		t.Fatal("unsupported interface")
	}
	if out, err := c.Collect(t.Context()); err != nil || len(out) != 0 {
		t.Fatalf("collect %v %v", out, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Collect(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
