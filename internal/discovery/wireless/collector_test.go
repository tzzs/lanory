package wireless

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lanory/lanory/internal/discovery"
	"github.com/lanory/lanory/internal/model"
)

func TestCollect(t *testing.T) {
	c := New()
	c.SetSupported(true)
	c.run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name + " " + strings.Join(args, " ") {
		case "ubus list hostapd.*":
			return []byte("hostapd.phy0-ap0\nhostapd.phy0-ap0\nhostapd.phyX | junk\nnot-an-ap\n"), nil
		case "ubus call hostapd.phy0-ap0 get_clients":
			return os.ReadFile("testdata/clients.json")
		default:
			t.Fatalf("unexpected command %s %v", name, args)
			return nil, nil
		}
	}
	rows, err := c.Collect(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("collect %v err %v", rows, err)
	}
	r := rows[0]
	if r.Source != model.SourceWireless || r.ObservedAt.IsZero() || r.Link.Interface != "phy0-ap0" || r.Link.LinkType != model.EdgeTypeWirelessAssoc || r.Link.RemoteMAC != "06:77:88:99:aa:d2" || r.Link.Extra["signal_dbm"] != "-51" || r.Link.Extra["frequency_mhz"] != "5180" {
		t.Fatalf("unexpected association %+v", r.Link)
	}
}

func TestNoRadioOrMissingTable(t *testing.T) {
	c := New()
	c.SetSupported(false)
	c.run = func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("unexpected ubus invocation")
		return nil, nil
	}
	if rows, err := c.Collect(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	c.SetSupported(true)
	c.run = func(context.Context, string, ...string) ([]byte, error) { return nil, nil }
	if _, err := c.Collect(t.Context()); !errors.Is(err, discovery.ErrNotSupported) {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"freq":5180}`, `{"clients":{"02:11:22:33:44:b7":{"assoc":true}}}`, "{"} {
		if rows, err := parseClients("wlan0", []byte(raw), time.Now()); err == nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
}
