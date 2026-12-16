package snmpv3

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/adapters/snapshot"
	"github.com/lanory/lanory/internal/model"
)

func config() adapters.Config {
	return adapters.Config{Vendor: Name, Address: "192.168.100.2", Port: 161,
		Credential: adapters.NewUSMCredential("synthetic", "test-only-auth", "test-only-privacy")}
}

func TestNoNetworkWithoutValidTargetAndCredentials(t *testing.T) {
	for _, mutate := range []func(*adapters.Config){
		func(c *adapters.Config) { c.Address = "example.test" },
		func(c *adapters.Config) { c.Address = "127.0.0.1" },
		func(c *adapters.Config) { c.Address = "::ffff:192.168.100.2" },
		func(c *adapters.Config) { c.Address = "192.0.2.116" },
		func(c *adapters.Config) { c.Address = "192.168.100.2:161" },
		func(c *adapters.Config) { c.Port = 443 },
		func(c *adapters.Config) { c.AllowInsecure = true },
		func(c *adapters.Config) { c.Snapshot = "invalid" },
		func(c *adapters.Config) { c.Credential = adapters.NoCredential() },
		func(c *adapters.Config) {
			c.Credential = adapters.NewCredential(adapters.CredentialToken, "", "simulated-token")
		},
		func(c *adapters.Config) {
			c.Credential = adapters.NewCredential(adapters.CredentialUSM, "synthetic", "test-only-auth")
		},
		func(c *adapters.Config) { c.Credential = adapters.NewUSMCredential("synthetic", "test-only-auth", "") },
	} {
		cfg := config()
		mutate(&cfg)
		a, err := New(cfg)
		if err != nil {
			continue
		}
		a.(*adapter).connect = func(*gosnmp.GoSNMP) error {
			t.Fatal("invalid configuration reached the transport")
			return nil
		}
		rows, err := a.Probe(t.Context())
		if err != nil || len(rows) > 0 || a.Status().Requests != 0 {
			t.Fatal("invalid configuration produced a result")
		}
	}
}

func TestCancelAndMalformedDatagram(t *testing.T) {
	for _, cancelRead := range []bool{true, false} {
		t.Run(fmt.Sprintf("cancel_%v", cancelRead), func(t *testing.T) {
			peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a, err := New(config())
			if err != nil {
				t.Fatal(err)
			}
			a.(*adapter).connect = func(c *gosnmp.GoSNMP) error {
				usm := c.SecurityParameters.(*gosnmp.UsmSecurityParameters)
				if c.Target != config().Address || c.Version != gosnmp.Version3 || c.SecurityModel != gosnmp.UserSecurityModel ||
					c.MsgFlags != gosnmp.AuthPriv || usm.PrivacyProtocol != gosnmp.AES || usm.AuthenticationProtocol != gosnmp.SHA256 ||
					c.Retries != 0 || c.Port != 161 || c.Transport != "udp" || c.UseUnconnectedUDPSocket {
					t.Error("unsafe management transport")
				}
				c.Target, c.Port = "127.0.0.1", uint16(peer.LocalAddr().(*net.UDPAddr).Port)
				return c.Connect()
			}
			done := make(chan error, 1)
			go func() {
				_, err := a.Probe(ctx)
				done <- err
			}()
			peer.SetReadDeadline(time.Now().Add(time.Second))
			buf := make([]byte, 2048)
			n, addr, err := peer.ReadFromUDP(buf)
			if err != nil || strings.Contains(string(buf[:n]), "synthetic") || strings.Contains(string(buf[:n]), "test-only-") {
				t.Fatalf("bad engine discovery: %v", err)
			}
			if cancelRead {
				cancel()
			} else if _, err := peer.WriteToUDP([]byte{0x30, 0x83, 0xff}, addr); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if cancelRead && !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel error = %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("read did not stop promptly")
			}
			if s := a.Status(); s.Authenticated || s.Requests != 1 || len(s.Detected) != 0 {
				t.Fatalf("bad status: %+v", s)
			}
		})
	}
}

func reply(vars ...gosnmp.SnmpPDU) *gosnmp.SnmpPacket {
	return &gosnmp.SnmpPacket{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: gosnmp.AuthPriv,
		PDUType: gosnmp.GetResponse, RequestID: 42, Variables: vars}
}

func row(index string, port int) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: adapters.BridgePortOID + "." + index, Type: gosnmp.Integer, Value: port}
}

func TestBridgePages(t *testing.T) {
	first := row("2.17.34.51.68.183", 2)
	zero := row("6.119.136.153.170.210", 0)
	next := gosnmp.SnmpPDU{Name: ".1.3.6.1.2.1.17.4.3.1.3.2.17.34.51.68.183", Type: gosnmp.Integer, Value: 3}
	calls := 0
	rows, truncated, err := readTable(t.Context(), time.Now(), func(oid string) (*gosnmp.SnmpPacket, error) {
		calls++
		switch oid {
		case adapters.BridgePortOID:
			return reply(first), nil
		case first.Name:
			return reply(zero, next), nil
		default:
			t.Fatal("unexpected OID")
			return nil, nil
		}
	})
	if err != nil || truncated || calls != 2 || len(rows) != 1 || rows[0].Source != model.SourceSNMP ||
		rows[0].Attributes["mac"] != "02:11:22:33:44:b7" || rows[0].Attributes["bridge_port"] != "2" {
		t.Fatalf("bad bridge table: %+v, %v", rows, err)
	}
}

func TestRejectMalformedPagesWithoutPartialResults(t *testing.T) {
	first := row("2.17.34.51.68.183", 2)
	insecure := reply(first)
	insecure.MsgFlags = gosnmp.AuthNoPriv
	wrongType := row("6.119.136.153.170.210", 5)
	wrongType.Type = gosnmp.Counter32
	for _, bad := range []*gosnmp.SnmpPacket{
		nil, reply(), insecure, reply(first, first), reply(first, wrongType),
		reply(first, row("2.17.34.51.68.182", 2)), reply(first, row("6.119.136.153.170.256", 1)),
		reply(first, row("6.119", 1)), reply(first, row("6.119.136.153.170.210", -1)),
		reply(first, row("6.119.136.153.170.210", 65536)), reply(first, row("7.119.136.153.170.210", 2)),
		reply(make([]gosnmp.SnmpPDU, pageSize+1)...),
	} {
		rows, _, err := readTable(t.Context(), time.Now(), func(string) (*gosnmp.SnmpPacket, error) { return bad, nil })
		if !errors.Is(err, errResponse) || len(rows) != 0 {
			t.Fatalf("malformed page accepted: %v", err)
		}
	}
}

func TestReadLimits(t *testing.T) {
	for _, count := range []int{1, pageSize} {
		n := 0
		rows, truncated, err := readTable(t.Context(), time.Now(), func(string) (*gosnmp.SnmpPacket, error) {
			var vars []gosnmp.SnmpPDU
			for range count {
				vars = append(vars, row(fmt.Sprintf("2.17.34.51.%d.%d", n/256, n%256), 2))
				n++
			}
			return reply(vars...), nil
		})
		if err != nil || !truncated || n != maxPages*count || len(rows) != min(n, snapshot.MaxClients) {
			t.Fatalf("limit failed: %v, %d results, %d bindings", err, len(rows), n)
		}
	}
}
