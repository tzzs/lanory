// Package snmpv3 performs a manual authPriv read of one bridge's forwarding table.
package snmpv3

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/lanory/lanory/internal/adapters"
	"github.com/lanory/lanory/internal/adapters/snapshot"
	"github.com/lanory/lanory/internal/discovery"
)

// Name distinguishes a live read from the snmp export profile.
const Name = "snmpv3"

const (
	pageSize = 16
	// One extra page distinguishes exactly 512 rows from a truncated table.
	maxPages = snapshot.MaxClients/pageSize + 1
)

var errResponse = errors.New("invalid SNMPv3 bridge response")

func init() {
	// GoSNMP's process-wide cache uses passphrases as map keys. Never retain
	// keys or passphrases across reads, even for the same device.
	gosnmp.PasswordCaching(false)
}

type adapter struct {
	cfg     adapters.Config
	connect func(*gosnmp.GoSNMP) error
	mu      sync.Mutex
	status  adapters.Status
}

// New prepares a single target. No session is opened until Probe.
func New(cfg adapters.Config) (adapters.Adapter, error) {
	if cfg.Vendor != Name || cfg.Snapshot != "" || cfg.AllowInsecure || (cfg.Port != 0 && cfg.Port != 161) {
		return nil, errors.New("invalid SNMPv3 configuration")
	}
	if cfg.Timeout <= 0 || cfg.Timeout > adapters.DefaultTimeout {
		cfg.Timeout = adapters.DefaultTimeout
	}
	a := &adapter{cfg: cfg, connect: (*gosnmp.GoSNMP).Connect}
	a.status = a.initialStatus()
	return a, nil
}

func (a *adapter) initialStatus() adapters.Status {
	return adapters.Status{AdapterID: a.cfg.ID, Vendor: Name, Claimed: a.Capabilities(), OperatingMode: adapters.ModeUnknown}
}

// Name returns the stable live reader ID.
func (a *adapter) Name() string { return Name }

// Manufacturer identifies the management protocol.
func (a *adapter) Manufacturer() string { return "SNMPv3" }

// Capabilities excludes link type because a learned MAC cannot establish it.
func (a *adapter) Capabilities() []adapters.Capability {
	return []adapters.Capability{adapters.CapClients}
}

// Fallback describes the passive data path.
func (a *adapter) Fallback() string { return adapters.FallbackPassive }

// Status returns the last read status.
func (a *adapter) Status() adapters.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.status
	s.Claimed, s.Detected = slices.Clone(s.Claimed), slices.Clone(s.Detected)
	return s
}

// Probe sends an engine discovery message and bounded GETBULK requests only.
func (a *adapter) Probe(ctx context.Context) ([]discovery.Result, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = a.initialStatus()
	a.status.CheckedAt = time.Now().UTC()
	defer func() { a.status.DurationMS = int(time.Since(a.status.CheckedAt).Milliseconds()) }()
	c := a.cfg.Credential
	ip, err := netip.ParseAddr(a.cfg.Address)
	if !c.Configured() || c.Kind() != adapters.CredentialUSM || err != nil || !ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" {
		a.status.Reason = "private IP and SNMPv3 authPriv credentials required"
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()
	client := &gosnmp.GoSNMP{
		Context: ctx, Target: ip.String(), Port: 161, Transport: "udp",
		Timeout: min(2*time.Second, a.cfg.Timeout), Retries: 0, MaxOids: 1,
		Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: gosnmp.AuthPriv,
		SecurityParameters: &gosnmp.UsmSecurityParameters{
			UserName: c.Username(), AuthenticationProtocol: gosnmp.SHA256, PrivacyProtocol: gosnmp.AES,
			AuthenticationPassphrase: c.Secret(), PrivacyPassphrase: c.PrivacySecret(),
		},
	}
	if err := a.connect(client); err != nil {
		_ = client.Close()
		return nil, ctx.Err()
	}
	conn := &boundedConn{Conn: client.Conn, remaining: 1} // engine discovery
	client.Conn = conn
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	rows, truncated, err := readTable(ctx, a.status.CheckedAt, func(oid string) (*gosnmp.SnmpPacket, error) {
		conn.remaining++
		return client.GetBulk([]string{oid}, 0, pageSize)
	})
	a.status.Requests = conn.sent
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Never return raw library errors, packet contents or peer diagnostics.
		a.status.Rejected = errors.Is(err, gosnmp.ErrUnknownUsername) || errors.Is(err, gosnmp.ErrWrongDigest) || errors.Is(err, gosnmp.ErrDecryption)
		if errors.Is(err, errResponse) {
			return nil, errResponse
		}
		return nil, nil
	}
	a.status.Reachable = true
	a.status.Authenticated = true
	a.status.Truncated = truncated
	a.status.Detected = adapters.ClientCapabilities(rows)
	return rows, nil
}

// GoSNMP can retransmit on a USM time or engine report even with Retries=0.
// Permit only discovery and one datagram per page, with one response each.
type boundedConn struct {
	net.Conn
	remaining, sent, received int
}

// Write enforces the current page's datagram budget.
func (c *boundedConn) Write(b []byte) (int, error) {
	if c.remaining <= 0 {
		return 0, errResponse
	}
	c.remaining--
	n, err := c.Conn.Write(b)
	if err == nil {
		c.sent++
	}
	return n, err
}

// Read accepts at most one bounded response per sent datagram.
func (c *boundedConn) Read(b []byte) (int, error) {
	if c.received >= c.sent {
		return 0, errResponse
	}
	c.received++
	n, err := c.Conn.Read(b)
	if n > 8192 {
		return 0, errResponse
	}
	return n, err
}

func readTable(ctx context.Context, observed time.Time, get func(string) (*gosnmp.SnmpPacket, error)) ([]discovery.Result, bool, error) {
	cursor, lastMAC := adapters.BridgePortOID, ""
	var rows []discovery.Result
	for range maxPages {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		p, err := get(cursor)
		if err != nil {
			return nil, false, err
		}
		if p == nil || p.Version != gosnmp.Version3 || p.SecurityModel != gosnmp.UserSecurityModel ||
			p.MsgFlags != gosnmp.AuthPriv || p.PDUType != gosnmp.GetResponse || p.RequestID == 0 ||
			p.Error != gosnmp.NoError || p.ErrorIndex != 0 || len(p.Variables) == 0 || len(p.Variables) > pageSize {
			return nil, false, errResponse
		}
		for _, v := range p.Variables {
			if v.Type == gosnmp.EndOfMibView {
				return rows, false, nil
			}
			if v.Name == adapters.BridgePortOID {
				return nil, false, errResponse
			}
			if !strings.HasPrefix(v.Name, adapters.BridgePortOID+".") {
				// GETBULK can cross the subtree boundary. Never follow or
				// publish any variable from the next column.
				return rows, false, nil
			}
			mac := adapters.BridgeMAC(v.Name)
			port, ok := v.Value.(int)
			if mac <= lastMAC || v.Type != gosnmp.Integer || !ok || port < 0 || port > 65535 {
				return nil, false, errResponse
			}
			cursor, lastMAC = v.Name, mac
			if port == 0 {
				continue
			}
			if len(rows) == snapshot.MaxClients {
				return rows, true, nil
			}
			rows = append(rows, discovery.Result{
				Kind: discovery.ResultGeneric, Source: adapters.ResultSource(Name), ObservedAt: observed,
				Attributes: map[string]string{"adapter": Name, "mac": mac, "bridge_port": strconv.Itoa(port)},
			})
		}
	}
	return rows, true, nil
}
