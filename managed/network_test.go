package managed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func writeFixtureFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectNetworkStatusHealthy(t *testing.T) {
	proc := t.TempDir()
	mods := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "6.12.0-amd64\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_congestion_control", "bbr\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic bbr\n")
	writeFixtureFile(t, proc, "net/core/default_qdisc", "fq\n")
	writeFixtureFile(t, proc, "net/core/rmem_max", "16777216\n")
	writeFixtureFile(t, proc, "net/core/wmem_max", "16777216\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_rmem", "4096 131072 16777216\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_wmem", "4096 16384 16777216\n")
	writeFixtureFile(t, proc, "net/core/somaxconn", "4096\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_fastopen", "3\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_mtu_probing", "1\n")
	writeFixtureFile(t, proc, "net/ipv4/ip_local_port_range", "10240\t65535\n")

	ns := collectNetworkStatusFrom(proc, []string{mods}, func() (int64, int64, bool) {
		return 1048576, 1048576, true
	})
	if ns == nil {
		t.Fatal("expected network status")
	}
	if ns.Kernel != "6.12.0-amd64" || ns.TCPCongestionControl != "bbr" || ns.DefaultQdisc != "fq" {
		t.Fatalf("unexpected core fields: %+v", ns)
	}
	if ns.BBRModuleAvailable == nil || !*ns.BBRModuleAvailable {
		t.Fatalf("expected bbr module available=true, got %+v", ns.BBRModuleAvailable)
	}
	if !reflect.DeepEqual(ns.TCPAvailableCongestionControl, []string{"reno", "cubic", "bbr"}) {
		t.Fatalf("unexpected available congestion controls: %+v", ns.TCPAvailableCongestionControl)
	}
	if ns.RmemMax == nil || *ns.RmemMax != 16777216 || ns.WmemMax == nil || *ns.WmemMax != 16777216 {
		t.Fatalf("unexpected socket buffers: %+v", ns)
	}
	if !reflect.DeepEqual(ns.TCPRmem, []int64{4096, 131072, 16777216}) || !reflect.DeepEqual(ns.TCPWmem, []int64{4096, 16384, 16777216}) {
		t.Fatalf("unexpected tcp buffers: %+v / %+v", ns.TCPRmem, ns.TCPWmem)
	}
	if ns.Somaxconn == nil || *ns.Somaxconn != 4096 || ns.TCPFastOpen == nil || *ns.TCPFastOpen != 3 || ns.TCPMTUProbing == nil || *ns.TCPMTUProbing != 1 {
		t.Fatalf("unexpected tcp tuning: %+v", ns)
	}
	if !reflect.DeepEqual(ns.IPLocalPortRange, []int64{10240, 65535}) {
		t.Fatalf("unexpected local port range: %+v", ns.IPLocalPortRange)
	}
	if ns.NofileSoft == nil || *ns.NofileSoft != 1048576 || ns.NofileHard == nil || *ns.NofileHard != 1048576 {
		t.Fatalf("unexpected nofile limits: %+v", ns)
	}
}

func TestCollectNetworkStatusBBRModuleDetection(t *testing.T) {
	proc := t.TempDir()
	modsWith := t.TempDir()
	modsWithout := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "6.6.15\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_congestion_control", "cubic\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic\n")
	writeFixtureFile(t, modsWith, "6.6.15/kernel/net/ipv4/tcp_bbr.ko.zst", "module")

	withMod := collectNetworkStatusFrom(proc, []string{modsWith}, nil)
	if withMod == nil || withMod.BBRModuleAvailable == nil || !*withMod.BBRModuleAvailable {
		t.Fatalf("expected bbr module detected from tcp_bbr.ko.zst: %+v", withMod)
	}
	withoutMod := collectNetworkStatusFrom(proc, []string{modsWithout}, nil)
	if withoutMod == nil || withoutMod.BBRModuleAvailable == nil || *withoutMod.BBRModuleAvailable {
		t.Fatalf("expected bbr module false when absent: %+v", withoutMod)
	}
}

func TestCollectNetworkStatusEmptyAndCorrupt(t *testing.T) {
	proc := t.TempDir()
	writeFixtureFile(t, proc, "net/core/rmem_max", "not-a-number\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_rmem", "1 2\n")
	writeFixtureFile(t, proc, "net/ipv4/ip_local_port_range", "50000 1000\n")
	if ns := collectNetworkStatusFrom(proc, nil, nil); ns != nil {
		t.Fatalf("expected nil for empty/corrupt proc fixture, got %+v", ns)
	}
}

func TestRunIncludesNetworkStatusInReport(t *testing.T) {
	orig := networkStatusCollector
	t.Cleanup(func() { networkStatusCollector = orig })
	rmem := int64(212992)
	bbrAvail := true
	networkStatusCollector = func() *NetworkStatus {
		return &NetworkStatus{
			Kernel:               "6.1.0",
			TCPCongestionControl: "cubic",
			BBRModuleAvailable:   &bbrAvail,
			RmemMax:              &rmem,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	reported := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/agent/enroll":
			w.Write([]byte(`{"data":{"host_id":2}}`))
		case "/api/v2/agent/desired":
			w.Write([]byte(`{"data":{"host_id":2,"revision":"netrev","enabled":true,"nodes":[],"poll_interval":1,"audit":{"enabled":false,"memory_mib":64,"disk_mib":1024}}}`))
		case "/api/v2/agent/report":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			reported <- body
			w.Write([]byte(`{"data":true}`))
			cancel()
		}
	}))
	defer server.Close()

	if err := Run(ctx, &conf.AgentConfig{APIHost: server.URL, HostID: 2, EnrollmentToken: "pn_enroll_fixture", Directory: t.TempDir()}, "fixture-version"); err != nil {
		t.Fatal(err)
	}
	select {
	case report := <-reported:
		netMap, ok := report["network"].(map[string]any)
		if !ok || netMap["tcp_congestion_control"] != "cubic" || netMap["kernel"] != "6.1.0" {
			t.Fatalf("expected network status in report, got %+v", report)
		}
	default:
		t.Fatal("missing report")
	}
}
