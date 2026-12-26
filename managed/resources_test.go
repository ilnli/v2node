package managed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func TestCollectHostResourcesFromMeminfo(t *testing.T) {
	dir := t.TempDir()
	// Fixture modelled after H7 (860 MiB / 0 Swap).
	meminfo := filepath.Join(dir, "meminfo")
	content := "MemTotal:         880640 kB\n" +
		"MemFree:           75776 kB\n" +
		"MemAvailable:     222208 kB\n" +
		"Buffers:           40960 kB\n" +
		"Cached:           245760 kB\n" +
		"SwapTotal:             0 kB\n" +
		"SwapFree:              0 kB\n"
	if err := os.WriteFile(meminfo, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	res := collectHostResourcesFrom(meminfo, 1)
	if res == nil {
		t.Fatal("expected resources")
	}
	if res.CPUCores != 1 || res.MemTotalBytes != 880640*1024 || res.MemAvailableBytes != 222208*1024 {
		t.Fatalf("unexpected resources: %+v", res)
	}
	if res.SwapTotalBytes != 0 || res.SwapFreeBytes != 0 {
		t.Fatalf("unexpected swap: %+v", res)
	}
	if res.WorkerMemLimitBytes != 326*1024*1024 {
		t.Fatalf("expected 326 MiB limit for 860 MiB host, got %d", res.WorkerMemLimitBytes)
	}

	// Old kernel without MemAvailable falls back to MemFree + Buffers + Cached.
	oldPath := filepath.Join(dir, "meminfo_old")
	oldContent := "MemTotal:        1048576 kB\nMemFree:          102400 kB\nBuffers:           51200 kB\nCached:           204800 kB\n"
	if err := os.WriteFile(oldPath, []byte(oldContent), 0644); err != nil {
		t.Fatal(err)
	}
	oldRes := collectHostResourcesFrom(oldPath, 2)
	wantAvail := int64(102400+51200+204800) * 1024
	if oldRes == nil || oldRes.MemAvailableBytes != wantAvail {
		t.Fatalf("expected fallback MemAvailable=%d, got %+v", wantAvail, oldRes)
	}

	// Empty/missing file with cpuCores <= 0 returns nil.
	if got := collectHostResourcesFrom(filepath.Join(dir, "missing"), 0); got != nil {
		t.Fatalf("expected nil for missing file and 0 cpus, got %+v", got)
	}
}

func TestComputeWorkerMemLimitTiers(t *testing.T) {
	mib := int64(1024 * 1024)
	cases := []struct {
		totalMiB int64
		wantMiB  int64
	}{
		{256, 153},  // 60% ceiling below 192 MiB floor
		{512, 194},  // 38% is 194.56 MiB -> 194 MiB
		{860, 326},  // 38% is 326.8 MiB -> 326 MiB
		{1024, 389}, // 38% is 389.12 MiB -> 389 MiB
		{2048, 1024},
		{4096, 2048},
		{8192, 0},
	}
	for _, tc := range cases {
		got := computeWorkerMemLimit(&HostResources{MemTotalBytes: tc.totalMiB * mib})
		if got != tc.wantMiB*mib {
			t.Fatalf("total=%d MiB: got %d MiB, want %d MiB", tc.totalMiB, got/mib, tc.wantMiB)
		}
	}
	if computeWorkerMemLimit(nil) != 0 || computeWorkerMemLimit(&HostResources{}) != 0 {
		t.Fatal("expected 0 for nil/empty resources")
	}
}

func TestBuildWorkerEnvInjectsOrPreservesGOMEMLIMIT(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "proxynode")
	if err := os.WriteFile(filepath.Join(dir, "geoip.dat"), []byte("geo"), 0644); err != nil {
		t.Fatal(err)
	}
	env := buildWorkerEnv([]string{"PATH=/usr/bin", "XRAY_LOCATION_ASSET=/old"}, bin, 326*1024*1024)
	if !slices.Contains(env, "GOMEMLIMIT=326MiB") {
		t.Fatalf("expected GOMEMLIMIT=326MiB, got %v", env)
	}
	if !slices.Contains(env, "XRAY_LOCATION_ASSET="+dir) || slices.Contains(env, "XRAY_LOCATION_ASSET=/old") {
		t.Fatalf("expected updated XRAY_LOCATION_ASSET=%s, got %v", dir, env)
	}

	// Explicit user override is preserved.
	custom := buildWorkerEnv([]string{"GOMEMLIMIT=500MiB"}, bin, 326*1024*1024)
	if !slices.Contains(custom, "GOMEMLIMIT=500MiB") || slices.Contains(custom, "GOMEMLIMIT=326MiB") {
		t.Fatalf("expected user GOMEMLIMIT preserved, got %v", custom)
	}

	// Zero limit leaves GOMEMLIMIT unset.
	none := buildWorkerEnv([]string{"PATH=/usr/bin"}, bin, 0)
	for _, entry := range none {
		if len(entry) >= 11 && entry[:11] == "GOMEMLIMIT=" {
			t.Fatalf("unexpected GOMEMLIMIT in %v", none)
		}
	}
}

func TestRunIncludesResourcesInReport(t *testing.T) {
	orig := hostResourcesCollector
	t.Cleanup(func() { hostResourcesCollector = orig })
	hostResourcesCollector = func() *HostResources {
		return &HostResources{
			CPUCores:            1,
			MemTotalBytes:       860 * 1024 * 1024,
			MemAvailableBytes:   217 * 1024 * 1024,
			WorkerMemLimitBytes: 326 * 1024 * 1024,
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
			w.Write([]byte(`{"data":{"host_id":2,"revision":"resrev","enabled":true,"nodes":[],"poll_interval":1,"audit":{"enabled":false,"memory_mib":64,"disk_mib":1024}}}`))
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
		resMap, ok := report["resources"].(map[string]any)
		if !ok || resMap["cpu_cores"] != float64(1) || resMap["mem_total_bytes"] != float64(860*1024*1024) {
			t.Fatalf("expected resources in report, got %+v", report)
		}
	default:
		t.Fatal("missing report")
	}
}
