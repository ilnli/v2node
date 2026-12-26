package managed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestOptimizeNetworkAppliesPanelParamsAndPersistsOrderedSysctl(t *testing.T) {
	proc := t.TempDir()
	sysctlDir := t.TempDir()
	modsLoadDir := t.TempDir()
	modRoots := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "6.1.0-54-cloud-amd64\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_congestion_control", "cubic\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic\n")
	writeFixtureFile(t, proc, "net/core/default_qdisc", "fq_codel\n")
	writeFixtureFile(t, proc, "net/core/rmem_max", "212992\n")
	writeFixtureFile(t, proc, "net/core/wmem_max", "212992\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_rmem", "4096 131072 3606784\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_wmem", "4096 16384 3606784\n")
	writeFixtureFile(t, proc, "net/core/somaxconn", "128\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_fastopen", "1\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_mtu_probing", "0\n")
	writeFixtureFile(t, proc, "net/ipv4/ip_local_port_range", "32768 60999\n")
	writeFixtureFile(t, modRoots, "6.1.0-54-cloud-amd64/kernel/net/ipv4/tcp_bbr.ko.zst", "module")

	raw := json.RawMessage(`{
		"default_qdisc": "fq",
		"tcp_congestion_control": "bbr",
		"rmem_max": 33554432,
		"wmem_max": 33554432,
		"tcp_rmem": [4096, 131072, 33554432],
		"tcp_wmem": [4096, 16384, 33554432],
		"somaxconn": 8192,
		"tcp_fastopen": 3,
		"tcp_mtu_probing": 1,
		"ip_local_port_range": [10240, 65535]
	}`)

	loadCalled := false
	loadBBR := func() error {
		loadCalled = true
		writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic bbr\n")
		return nil
	}

	res, err := optimizeNetworkWith(raw, proc, sysctlDir, modsLoadDir, []string{modRoots}, nil, loadBBR)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !loadCalled || !res.RestartWorker || len(res.ChangedKeys) != 10 {
		t.Fatalf("unexpected result: loadCalled=%v res=%+v", loadCalled, res)
	}
	modConf, err := os.ReadFile(filepath.Join(modsLoadDir, "proxynode-bbr.conf"))
	if err != nil || string(modConf) != "tcp_bbr\n" {
		t.Fatalf("unexpected modules-load conf: %q err=%v", modConf, err)
	}
	if got := readProcSysString(proc, "net/core/default_qdisc"); got != "fq" {
		t.Fatalf("expected fq, got %q", got)
	}
	if got := readProcSysString(proc, "net/ipv4/tcp_congestion_control"); got != "bbr" {
		t.Fatalf("expected bbr, got %q", got)
	}
	if got := readProcSysString(proc, "net/core/rmem_max"); got != "33554432" {
		t.Fatalf("expected 33554432, got %q", got)
	}
	if got := readProcSysString(proc, "net/ipv4/tcp_fastopen"); got != "3" {
		t.Fatalf("expected tcp_fastopen=3, got %q", got)
	}
	sysctlConfBytes, err := os.ReadFile(filepath.Join(sysctlDir, "99-proxynode-network.conf"))
	if err != nil {
		t.Fatal(err)
	}
	sysctlConf := string(sysctlConfBytes)
	qIdx := strings.Index(sysctlConf, "net.core.default_qdisc = fq")
	bIdx := strings.Index(sysctlConf, "net.ipv4.tcp_congestion_control = bbr")
	if qIdx < 0 || bIdx < 0 || qIdx >= bIdx {
		t.Fatalf("expected default_qdisc before tcp_congestion_control in:\n%s", sysctlConf)
	}
	if !strings.Contains(sysctlConf, "net.ipv4.tcp_fastopen = 3") {
		t.Fatalf("expected tcp_fastopen persisted in:\n%s", sysctlConf)
	}

	// Second call with identical params must be idempotent.
	loadCalled = false
	res2, err := optimizeNetworkWith(raw, proc, sysctlDir, modsLoadDir, []string{modRoots}, nil, loadBBR)
	if err != nil {
		t.Fatalf("unexpected second run error: %v", err)
	}
	if loadCalled || res2.RestartWorker || len(res2.ChangedKeys) != 0 {
		t.Fatalf("expected idempotent second run, got loadCalled=%v res=%+v", loadCalled, res2)
	}
	sysctlConfBytes2, err := os.ReadFile(filepath.Join(sysctlDir, "99-proxynode-network.conf"))
	if err != nil || string(sysctlConfBytes2) != sysctlConf {
		t.Fatalf("expected sysctl conf unchanged after idempotent run")
	}
}

func TestOptimizeNetworkSubsetLeavesOmittedBuffersUntouchedAndPersistsMatching(t *testing.T) {
	proc := t.TempDir()
	sysctlDir := t.TempDir()
	modsLoadDir := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "6.1.0-54-amd64\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_congestion_control", "bbr\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic bbr\n")
	writeFixtureFile(t, proc, "net/core/default_qdisc", "fq\n")
	writeFixtureFile(t, proc, "net/core/rmem_max", "134217728\n")
	writeFixtureFile(t, proc, "net/core/wmem_max", "134217728\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_rmem", "4096 131072 536870912\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_wmem", "4096 16384 536870912\n")
	writeFixtureFile(t, proc, "net/core/somaxconn", "8192\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_mtu_probing", "0\n")
	writeFixtureFile(t, proc, "net/ipv4/ip_local_port_range", "32768 60999\n")

	raw := json.RawMessage(`{"default_qdisc":"fq","tcp_mtu_probing":1,"ip_local_port_range":[10240,65535]}`)
	res, err := optimizeNetworkWith(raw, proc, sysctlDir, modsLoadDir, nil, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.RestartWorker {
		t.Fatalf("expected RestartWorker=false when rmem_max/wmem_max unchanged")
	}
	want := []string{"net.ipv4.tcp_mtu_probing", "net.ipv4.ip_local_port_range"}
	if !reflect.DeepEqual(res.ChangedKeys, want) {
		t.Fatalf("changed keys=%v want=%v", res.ChangedKeys, want)
	}
	if got := readProcSysString(proc, "net/core/rmem_max"); got != "134217728" {
		t.Fatalf("rmem_max modified: %s", got)
	}
	if got := readProcSysString(proc, "net/ipv4/tcp_rmem"); got != "4096 131072 536870912" {
		t.Fatalf("tcp_rmem modified: %s", got)
	}
	if got := readProcSysString(proc, "net/ipv4/ip_local_port_range"); got != "10240 65535" {
		t.Fatalf("unexpected port range: %s", got)
	}
	sysctlConf, err := os.ReadFile(filepath.Join(sysctlDir, "99-proxynode-network.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sysctlConf), "net.core.default_qdisc = fq") {
		t.Fatalf("expected already-matching requested default_qdisc persisted in:\n%s", sysctlConf)
	}
}

func TestOptimizeNetworkRejectsInvalidParams(t *testing.T) {
	proc := t.TempDir()
	sysctlDir := t.TempDir()
	modsLoadDir := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "6.1.0\n")
	writeFixtureFile(t, proc, "net/core/rmem_max", "212992\n")

	cases := []struct {
		name string
		raw  string
	}{
		{"empty_raw", ""},
		{"null", "null"},
		{"empty_object", "{}"},
		{"unknown_key", `{"vm.swappiness":10}`},
		{"null_value", `{"rmem_max":null}`},
		{"trailing_data", `{"rmem_max":16777216} {}`},
		{"buffer_too_small", `{"rmem_max":1024}`},
		{"buffer_too_large", `{"wmem_max":999999999}`},
		{"bad_qdisc", `{"default_qdisc":"badq"}`},
		{"bad_cc", `{"tcp_congestion_control":"vegas"}`},
		{"unsorted_tcp_rmem", `{"tcp_rmem":[131072,4096,16777216]}`},
		{"bad_fastopen", `{"tcp_fastopen":4}`},
		{"bad_mtu", `{"tcp_mtu_probing":3}`},
		{"narrow_port_range", `{"ip_local_port_range":[50000,50500]}`},
		{"inverted_port_range", `{"ip_local_port_range":[60000,10000]}`},
		{"low_port_bound", `{"ip_local_port_range":[80,65535]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := optimizeNetworkWith(json.RawMessage(tc.raw), proc, sysctlDir, modsLoadDir, nil, nil, nil); err == nil {
				t.Fatalf("expected error for %s (%s)", tc.name, tc.raw)
			}
		})
	}
	if got := readProcSysString(proc, "net/core/rmem_max"); got != "212992" {
		t.Fatalf("rmem_max should remain untouched after rejected calls, got %q", got)
	}
}

func TestOptimizeNetworkWithoutBBRModuleAppliesOtherRequestedParams(t *testing.T) {
	proc := t.TempDir()
	sysctlDir := t.TempDir()
	modsLoadDir := t.TempDir()
	writeFixtureFile(t, proc, "kernel/osrelease", "4.4.0-openvz\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_congestion_control", "cubic\n")
	writeFixtureFile(t, proc, "net/ipv4/tcp_available_congestion_control", "reno cubic\n")
	writeFixtureFile(t, proc, "net/core/default_qdisc", "pfifo_fast\n")
	writeFixtureFile(t, proc, "net/core/rmem_max", "212992\n")
	writeFixtureFile(t, proc, "net/core/wmem_max", "212992\n")

	raw := json.RawMessage(`{"default_qdisc":"fq","tcp_congestion_control":"bbr","rmem_max":16777216,"wmem_max":16777216}`)
	res, err := optimizeNetworkWith(raw, proc, sysctlDir, modsLoadDir, []string{t.TempDir()}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "tcp_bbr") {
		t.Fatalf("expected missing tcp_bbr error, got %v", err)
	}
	if !res.RestartWorker {
		t.Fatalf("expected RestartWorker=true after changing UDP buffers")
	}
	if got := readProcSysString(proc, "net/ipv4/tcp_congestion_control"); got != "cubic" {
		t.Fatalf("expected cc to remain cubic, got %q", got)
	}
	if got := readProcSysString(proc, "net/core/default_qdisc"); got != "fq" {
		t.Fatalf("expected fq applied, got %q", got)
	}
	if got := readProcSysString(proc, "net/core/rmem_max"); got != "16777216" {
		t.Fatalf("expected rmem_max raised, got %q", got)
	}
}

func TestRunExecutesOptimizeNetworkCommand(t *testing.T) {
	origOpt := networkOptimizer
	origCol := networkStatusCollector
	t.Cleanup(func() {
		networkOptimizer = origOpt
		networkStatusCollector = origCol
	})

	cc := "cubic"
	var gotParams string
	networkOptimizer = func(raw json.RawMessage) (NetworkOptimizeResult, error) {
		gotParams = string(raw)
		cc = "bbr"
		return NetworkOptimizeResult{ChangedKeys: []string{"net.ipv4.tcp_congestion_control"}, RestartWorker: false}, nil
	}
	networkStatusCollector = func() *NetworkStatus {
		return &NetworkStatus{Kernel: "6.1.0", TCPCongestionControl: cc}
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
			w.Write([]byte(`{"data":{"host_id":2,"revision":"optrev","enabled":true,"nodes":[],"poll_interval":1,"audit":{"enabled":false,"memory_mib":64,"disk_mib":1024},"command":{"id":"cmd-opt-1","action":"optimize_network","params":{"tcp_congestion_control":"bbr","rmem_max":33554432}}}}`))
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
	if !strings.Contains(gotParams, `"rmem_max":33554432`) || !strings.Contains(gotParams, `"tcp_congestion_control":"bbr"`) {
		t.Fatalf("expected command.params forwarded to optimizer, got %q", gotParams)
	}
	select {
	case report := <-reported:
		cmd, _ := report["command"].(map[string]any)
		netMap, _ := report["network"].(map[string]any)
		if cmd["id"] != "cmd-opt-1" || cmd["state"] != "succeeded" {
			t.Fatalf("unexpected command ack: %+v", cmd)
		}
		if netMap["tcp_congestion_control"] != "bbr" {
			t.Fatalf("expected refreshed network status=bbr in same report, got %+v", netMap)
		}
	default:
		t.Fatal("missing report")
	}
}
