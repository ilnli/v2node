package managed

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func selfSignedFixture(t *testing.T, domain string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func TestPortHopRenderNftAndIPTables(t *testing.T) {
	rules := []PortHopRule{
		{NodeID: 20, ListenIP: "192.0.2.10", TargetPort: 2083, Ranges: []PortRange{{From: 30000, To: 30099}}},
		{NodeID: 10, ListenIP: "0.0.0.0", TargetPort: 2053, Ranges: []PortRange{{From: 40000, To: 40000}, {From: 31000, To: 31010}}},
		{NodeID: 30, ListenIP: "2001:db8::1", TargetPort: 2096, Ranges: []PortRange{{From: 32000, To: 32050}}},
	}
	nft := renderNftPortHopRuleset(rules)
	for _, want := range []string{
		"table inet proxynode_porthop",
		"udp dport 31000-31010 redirect to :2053",
		"udp dport 40000 redirect to :2053",
		"ip daddr 192.0.2.10 udp dport 30000-30099 redirect to :2083",
		"ip6 daddr 2001:db8::1 udp dport 32000-32050 redirect to :2096",
	} {
		if !strings.Contains(nft, want) {
			t.Fatalf("missing %q in nft ruleset:\n%s", want, nft)
		}
	}
	if empty := renderNftPortHopRuleset(nil); !strings.Contains(empty, "delete table inet proxynode_porthop") {
		t.Fatalf("unexpected cleanup ruleset: %s", empty)
	}

	v4, v6 := renderIPTablesPortHopArgs(rules)
	if len(v4) != 3 || len(v6) != 3 {
		t.Fatalf("expected 3 v4 and 3 v6 args, got v4=%d v6=%d", len(v4), len(v6))
	}
	if !strings.Contains(strings.Join(v4[2], " "), "-d 192.0.2.10") || !strings.Contains(strings.Join(v6[2], " "), "-d 2001:db8::1") {
		t.Fatalf("unexpected iptables addr filters: v4=%v v6=%v", v4, v6)
	}
}

func TestValidatePortHopRules(t *testing.T) {
	if err := validatePortHopRules([]PortHopRule{
		{NodeID: 1, ListenIP: "0.0.0.0", TargetPort: 2053, Ranges: []PortRange{{From: 30000, To: 30099}}},
		{NodeID: 2, ListenIP: "0.0.0.0", TargetPort: 2083, Ranges: []PortRange{{From: 30100, To: 30199}}},
	}); err != nil {
		t.Fatalf("expected valid rules, got %v", err)
	}
	many := make([]PortRange, 17)
	for i := range many {
		many[i] = PortRange{From: 30000 + i*10, To: 30005 + i*10}
	}
	cases := [][]PortHopRule{
		{{NodeID: 1, TargetPort: 2053, Ranges: []PortRange{{From: 80, To: 90}}}},
		{{NodeID: 1, TargetPort: 2053, Ranges: []PortRange{{From: 30100, To: 30000}}}},
		{{NodeID: 1, TargetPort: 2053, Ranges: many}},
		{
			{NodeID: 1, TargetPort: 2053, Ranges: []PortRange{{From: 30000, To: 30100}}},
			{NodeID: 2, TargetPort: 2083, Ranges: []PortRange{{From: 30050, To: 30150}}},
		},
		{
			{NodeID: 1, TargetPort: 2053, Ranges: []PortRange{{From: 30000, To: 30100}}},
			{NodeID: 2, TargetPort: 30050, Ranges: []PortRange{{From: 31000, To: 31100}}},
		},
	}
	for i, tc := range cases {
		if err := validatePortHopRules(tc); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
}

func TestPrepareValidatesPortHoppingAndUDPConflicts(t *testing.T) {
	certPEM, keyPEM := selfSignedFixture(t, "hy2.example")
	cert := &Certificate{ID: 1, Revision: "cert1", Mode: "remote", Domain: "hy2.example", PEM: certPEM, PrivateKey: keyPEM}
	identity := Identity{APIHost: "https://panel.example", HostID: 1, Key: "pn_host_test"}

	hy2Cfg := json.RawMessage(`{"protocol":"hysteria2","listen_ip":"0.0.0.0","server_port":2053,"network":"tcp","tls":1,"tls_settings":{"server_name":"hy2.example"}}`)
	tuicCfg := json.RawMessage(`{"protocol":"tuic","listen_ip":"0.0.0.0","server_port":30050,"network":"tcp","tls":1,"tls_settings":{"server_name":"hy2.example"}}`)
	vlessCfg := json.RawMessage(`{"protocol":"vless","listen_ip":"0.0.0.0","server_port":8443,"network":"tcp","tls":1,"tls_settings":{"server_name":"hy2.example"}}`)

	okManifest := Manifest{
		HostID: 1, Revision: "r1", Enabled: true,
		Nodes: []Node{{ID: 10, Enabled: true, Config: hy2Cfg, Certificate: cert, PortHopping: []PortRange{{From: 30000, To: 30099}}}},
	}
	prepared, err := Prepare(okManifest, identity, t.TempDir())
	if err != nil {
		t.Fatalf("unexpected prepare error: %v", err)
	}
	want := []PortHopRule{{NodeID: 10, ListenIP: "0.0.0.0", TargetPort: 2053, Ranges: []PortRange{{From: 30000, To: 30099}}}}
	if !reflect.DeepEqual(prepared.PortHopping, want) {
		t.Fatalf("prepared port hopping=%+v want=%+v", prepared.PortHopping, want)
	}

	// Non-hysteria2 must fail.
	badProto := Manifest{
		HostID: 1, Revision: "r2", Enabled: true,
		Nodes: []Node{{ID: 11, Enabled: true, Config: vlessCfg, Certificate: cert, PortHopping: []PortRange{{From: 30000, To: 30010}}}},
	}
	if _, err := Prepare(badProto, identity, t.TempDir()); err == nil || !strings.Contains(err.Error(), "hysteria2") {
		t.Fatalf("expected non-hysteria2 rejection, got %v", err)
	}

	// Overlap with another UDP listener (both orders) must fail.
	for _, nodes := range [][]Node{
		{
			{ID: 10, Enabled: true, Config: hy2Cfg, Certificate: cert, PortHopping: []PortRange{{From: 30000, To: 30099}}},
			{ID: 12, Enabled: true, Config: tuicCfg, Certificate: cert},
		},
		{
			{ID: 12, Enabled: true, Config: tuicCfg, Certificate: cert},
			{ID: 10, Enabled: true, Config: hy2Cfg, Certificate: cert, PortHopping: []PortRange{{From: 30000, To: 30099}}},
		},
	} {
		if _, err := Prepare(Manifest{HostID: 1, Revision: "r3", Enabled: true, Nodes: nodes}, identity, t.TempDir()); err == nil || !strings.Contains(err.Error(), "conflicts") {
			t.Fatalf("expected UDP conflict rejection, got %v", err)
		}
	}
}

func TestPortHopApplierNoopWhenEmpty(t *testing.T) {
	if err := applyPortHopping(nil); err != nil {
		t.Fatalf("expected empty port hopping to be a safe no-op, got %v", err)
	}
}

func TestRunClearsPortHoppingOnRevocationAndShutdown(t *testing.T) {
	orig := portHopApplier
	t.Cleanup(func() { portHopApplier = orig })
	var calls []int
	portHopApplier = func(rules []PortHopRule) error {
		calls = append(calls, len(rules))
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/agent/enroll":
			w.Write([]byte(`{"data":{"host_id":2}}`))
		case "/api/v2/agent/desired":
			w.WriteHeader(http.StatusUnauthorized)
		case "/api/v2/agent/report":
			w.Write([]byte(`{"data":true}`))
			cancel()
		}
	}))
	defer server.Close()

	if err := Run(ctx, &conf.AgentConfig{APIHost: server.URL, HostID: 2, EnrollmentToken: "pn_enroll_fixture", Directory: t.TempDir()}, "fixture-version"); err != nil {
		t.Fatal(err)
	}
	if len(calls) < 2 || calls[0] != 0 || calls[len(calls)-1] != 0 {
		t.Fatalf("expected clear calls on revocation and shutdown, got %v", calls)
	}
}

func TestApplyRollsBackPortHopError(t *testing.T) {
	orig := portHopApplier
	t.Cleanup(func() { portHopApplier = orig })
	var calls []int
	portHopApplier = func(rules []PortHopRule) error {
		calls = append(calls, len(rules))
		return errors.New("nft failed")
	}
	state := &runtimeState{directory: t.TempDir(), identity: Identity{APIHost: "https://panel.example", HostID: 1, Key: "pn_host_test"}}
	err := state.apply(context.Background(), Manifest{HostID: 1, Revision: "hopfail", Enabled: true, Nodes: nil}, false)
	if err == nil || !strings.Contains(err.Error(), "apply port hopping") {
		t.Fatalf("expected apply port hopping error, got %v", err)
	}
	if len(calls) < 2 {
		t.Fatalf("expected rollback clear call, got %v", calls)
	}
	if state.applied != nil {
		t.Fatalf("state.applied should remain nil after rollback")
	}
}
