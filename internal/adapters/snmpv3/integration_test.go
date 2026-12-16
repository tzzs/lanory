package snmpv3

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/lanory/lanory/internal/adapters"
)

// TestNetSNMP runs an opt-in local agent with an isolated configuration and
// two synthetic bridge entries. The caller supplies a modern snmpd executable,
// never a device address. The production address and port guard stays intact.
func TestNetSNMP(t *testing.T) {
	bin := os.Getenv("LANORY_TEST_SNMPD")
	if !filepath.IsAbs(bin) {
		t.Skip("set LANORY_TEST_SNMPD to an absolute path to Net-SNMP snmpd with SHA-256 support")
	}
	dir := t.TempDir()
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := socket.LocalAddr().(*net.UDPAddr).Port
	socket.Close()
	conf := fmt.Sprintf(`agentaddress udp:127.0.0.1:%d
createUser synthetic SHA-256 test-only-auth AES test-only-privacy
rouser synthetic priv %s
override %s.2.17.34.51.68.183 integer 2
override %s.6.119.136.153.170.210 integer 0
`, port, adapters.BridgePortOID, adapters.BridgePortOID, adapters.BridgePortOID)
	if err := os.WriteFile(filepath.Join(dir, "agent.conf"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-f", "-C", "-c", "agent.conf", "-Lf", "agent.log", "-p", "agent.pid")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "SNMPCONFPATH=" + dir, "SNMP_PERSISTENT_DIR=" + dir, "MIBS=", "MIBDIRS=" + dir}
	if libs := os.Getenv("LANORY_TEST_SNMPD_LIBS"); libs != "" {
		cmd.Env = append(cmd.Env, "DYLD_LIBRARY_PATH="+libs)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	for {
		log, _ := os.ReadFile(filepath.Join(dir, "agent.log"))
		if strings.Contains(string(log), "NET-SNMP version") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("test agent failed to start")
		case <-time.After(20 * time.Millisecond):
		}
	}
	reader, err := New(adapters.Config{
		Vendor: Name, Address: "192.168.100.2", Port: 161,
		Credential: adapters.NewUSMCredential("synthetic", "test-only-auth", "test-only-privacy"),
	})
	if err != nil {
		t.Fatal(err)
	}
	reader.(*adapter).connect = func(c *gosnmp.GoSNMP) error {
		c.Target, c.Port = "127.0.0.1", uint16(port)
		return c.Connect()
	}
	rows, err := reader.Probe(ctx)
	s := reader.Status()
	if err != nil || s.Requests != 2 || !s.Authenticated || s.Truncated || len(rows) != 1 ||
		rows[0].Attributes["mac"] != "02:11:22:33:44:b7" || rows[0].Attributes["bridge_port"] != "2" {
		t.Fatalf("unexpected bridge result: %v, %d rows, status %+v", err, len(rows), s)
	}
}
