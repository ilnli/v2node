package managed

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	maxProcSysBytes  = 4096
	maxNetworkString = 128
	maxNofileLimit   = int64(1) << 50
)

// NetworkStatus captures read-only host kernel and socket tuning parameters.
type NetworkStatus struct {
	Kernel                        string   `json:"kernel,omitempty"`
	TCPCongestionControl          string   `json:"tcp_congestion_control,omitempty"`
	TCPAvailableCongestionControl []string `json:"tcp_available_congestion_control,omitempty"`
	BBRModuleAvailable            *bool    `json:"bbr_module_available,omitempty"`
	DefaultQdisc                  string   `json:"default_qdisc,omitempty"`
	RmemMax                       *int64   `json:"rmem_max,omitempty"`
	WmemMax                       *int64   `json:"wmem_max,omitempty"`
	TCPRmem                       []int64  `json:"tcp_rmem,omitempty"`
	TCPWmem                       []int64  `json:"tcp_wmem,omitempty"`
	Somaxconn                     *int64   `json:"somaxconn,omitempty"`
	TCPFastOpen                   *int64   `json:"tcp_fastopen,omitempty"`
	TCPMTUProbing                 *int64   `json:"tcp_mtu_probing,omitempty"`
	IPLocalPortRange              []int64  `json:"ip_local_port_range,omitempty"`
	NofileSoft                    *int64   `json:"nofile_soft,omitempty"`
	NofileHard                    *int64   `json:"nofile_hard,omitempty"`
}

var networkStatusCollector = collectNetworkStatus

func collectNetworkStatusFrom(procSysRoot string, moduleRoots []string, getNofile func() (int64, int64, bool)) *NetworkStatus {
	ns := &NetworkStatus{}
	hasAny := false

	if v := readProcSysString(procSysRoot, "kernel/osrelease"); v != "" {
		ns.Kernel = v
		hasAny = true
	}
	if v := readProcSysString(procSysRoot, "net/ipv4/tcp_congestion_control"); v != "" {
		ns.TCPCongestionControl = v
		hasAny = true
	}
	if v := readProcSysString(procSysRoot, "net/ipv4/tcp_available_congestion_control"); v != "" {
		fields := strings.Fields(v)
		if len(fields) > 32 {
			fields = fields[:32]
		}
		if len(fields) > 0 {
			ns.TCPAvailableCongestionControl = fields
			hasAny = true
		}
	}
	if v := readProcSysString(procSysRoot, "net/core/default_qdisc"); v != "" {
		ns.DefaultQdisc = v
		hasAny = true
	}
	if v, ok := readProcSysInt(procSysRoot, "net/core/rmem_max"); ok {
		ns.RmemMax = &v
		hasAny = true
	}
	if v, ok := readProcSysInt(procSysRoot, "net/core/wmem_max"); ok {
		ns.WmemMax = &v
		hasAny = true
	}
	if v := readProcSysIntSlice(procSysRoot, "net/ipv4/tcp_rmem", 3); v != nil {
		ns.TCPRmem = v
		hasAny = true
	}
	if v := readProcSysIntSlice(procSysRoot, "net/ipv4/tcp_wmem", 3); v != nil {
		ns.TCPWmem = v
		hasAny = true
	}
	if v, ok := readProcSysInt(procSysRoot, "net/core/somaxconn"); ok {
		ns.Somaxconn = &v
		hasAny = true
	}
	if v, ok := readProcSysInt(procSysRoot, "net/ipv4/tcp_fastopen"); ok {
		ns.TCPFastOpen = &v
		hasAny = true
	}
	if v, ok := readProcSysInt(procSysRoot, "net/ipv4/tcp_mtu_probing"); ok {
		ns.TCPMTUProbing = &v
		hasAny = true
	}
	if v := readProcSysIntSlice(procSysRoot, "net/ipv4/ip_local_port_range", 2); v != nil && v[0] >= 1 && v[0] <= v[1] && v[1] <= 65535 {
		ns.IPLocalPortRange = v
		hasAny = true
	}

	if ns.Kernel != "" || len(ns.TCPAvailableCongestionControl) > 0 || ns.TCPCongestionControl != "" {
		available := detectBBRModule(ns.Kernel, ns.TCPCongestionControl, ns.TCPAvailableCongestionControl, moduleRoots)
		ns.BBRModuleAvailable = &available
		hasAny = true
	}

	if getNofile != nil {
		if soft, hard, ok := getNofile(); ok {
			if soft >= 0 {
				s := min(soft, maxNofileLimit)
				ns.NofileSoft = &s
				hasAny = true
			}
			if hard >= 0 {
				h := min(hard, maxNofileLimit)
				ns.NofileHard = &h
				hasAny = true
			}
		}
	}

	if !hasAny {
		return nil
	}
	return ns
}

func detectBBRModule(kernel, current string, available []string, moduleRoots []string) bool {
	if current == "bbr" || slices.Contains(available, "bbr") {
		return true
	}
	if kernel == "" {
		return false
	}
	names := []string{"tcp_bbr.ko", "tcp_bbr.ko.gz", "tcp_bbr.ko.xz", "tcp_bbr.ko.zst"}
	for _, root := range moduleRoots {
		for _, name := range names {
			path := filepath.Join(root, kernel, "kernel", "net", "ipv4", name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func readProcSysString(root, rel string) string {
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxProcSysBytes))
	if err != nil {
		return ""
	}
	val := strings.TrimSpace(string(buf))
	if len(val) > maxNetworkString {
		val = val[:maxNetworkString]
	}
	return val
}

func readProcSysInt(root, rel string) (int64, bool) {
	raw := readProcSysString(root, rel)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 || v > maxNofileLimit {
		return 0, false
	}
	return v, true
}

func readProcSysIntSlice(root, rel string, count int) []int64 {
	raw := readProcSysString(root, rel)
	if raw == "" {
		return nil
	}
	fields := strings.Fields(raw)
	if len(fields) != count {
		return nil
	}
	out := make([]int64, count)
	for i, field := range fields {
		v, err := strconv.ParseInt(field, 10, 64)
		if err != nil || v < 0 || v > maxNofileLimit {
			return nil
		}
		out[i] = v
	}
	return out
}
