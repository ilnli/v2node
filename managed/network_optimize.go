package managed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	minBufferBytes    = int64(212992)    // 208 KiB
	maxBufferBytes    = int64(268435456) // 256 MiB
	minTCPBufferBytes = int64(4096)
	maxTCPBufferBytes = int64(536870912) // 512 MiB
	minSomaxconn      = int64(128)
	maxSomaxconn      = int64(65535)
	minPortBound      = int64(1024)
	maxPortBound      = int64(65535)
	minPortSpan       = int64(1000)
)

var (
	allowedQdiscs = map[string]bool{
		"fq":         true,
		"fq_codel":   true,
		"fq_pie":     true,
		"cake":       true,
		"pfifo_fast": true,
	}
	allowedCongestionControls = map[string]bool{
		"bbr":   true,
		"bbr2":  true,
		"bbr3":  true,
		"cubic": true,
		"reno":  true,
	}
	allowedOptimizeParamKeys = map[string]bool{
		"default_qdisc":          true,
		"tcp_congestion_control": true,
		"rmem_max":               true,
		"wmem_max":               true,
		"tcp_rmem":               true,
		"tcp_wmem":               true,
		"somaxconn":              true,
		"tcp_fastopen":           true,
		"tcp_mtu_probing":        true,
		"ip_local_port_range":    true,
	}
)

// NetworkOptimizeParams defines the allowlisted sysctl parameters accepted from the panel.
type NetworkOptimizeParams struct {
	DefaultQdisc         *string `json:"default_qdisc,omitempty"`
	TCPCongestionControl *string `json:"tcp_congestion_control,omitempty"`
	RmemMax              *int64  `json:"rmem_max,omitempty"`
	WmemMax              *int64  `json:"wmem_max,omitempty"`
	TCPRmem              []int64 `json:"tcp_rmem,omitempty"`
	TCPWmem              []int64 `json:"tcp_wmem,omitempty"`
	Somaxconn            *int64  `json:"somaxconn,omitempty"`
	TCPFastOpen          *int64  `json:"tcp_fastopen,omitempty"`
	TCPMTUProbing        *int64  `json:"tcp_mtu_probing,omitempty"`
	IPLocalPortRange     []int64 `json:"ip_local_port_range,omitempty"`
}

// NetworkOptimizeResult reports what the panel-directed network optimizer applied.
type NetworkOptimizeResult struct {
	ChangedKeys       []string
	RestartWorker     bool
	UnsupportedReason string
}

type sysctlChange struct {
	key     string
	procRel string
	value   string
}

var canonicalSysctlOrder = []string{
	"net.core.default_qdisc",
	"net.ipv4.tcp_congestion_control",
	"net.core.rmem_max",
	"net.core.wmem_max",
	"net.ipv4.tcp_rmem",
	"net.ipv4.tcp_wmem",
	"net.core.somaxconn",
	"net.ipv4.tcp_fastopen",
	"net.ipv4.tcp_mtu_probing",
	"net.ipv4.ip_local_port_range",
}

var networkOptimizer = optimizeNetwork

func parseNetworkOptimizeParams(raw json.RawMessage) (NetworkOptimizeParams, error) {
	var params NetworkOptimizeParams
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return params, errors.New("optimize_network requires params")
	}
	if trimmed[0] != '{' {
		return params, errors.New("optimize_network params must be a JSON object")
	}

	var rawMap map[string]json.RawMessage
	rawDec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := rawDec.Decode(&rawMap); err != nil {
		return params, fmt.Errorf("invalid optimize_network params: %w", err)
	}
	var trailing any
	if err := rawDec.Decode(&trailing); err != io.EOF {
		return params, errors.New("invalid optimize_network params: trailing data")
	}
	if len(rawMap) == 0 {
		return params, errors.New("optimize_network params must contain at least one parameter")
	}
	for k, v := range rawMap {
		if !allowedOptimizeParamKeys[k] {
			return params, fmt.Errorf("unsupported network optimization parameter: %s", k)
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return params, fmt.Errorf("network optimization parameter %s cannot be null", k)
		}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&params); err != nil {
		return params, fmt.Errorf("invalid optimize_network params: %w", err)
	}
	if err := dec.Decode(&trailing); err != io.EOF {
		return params, errors.New("invalid optimize_network params: trailing data")
	}

	if params.DefaultQdisc != nil && !allowedQdiscs[*params.DefaultQdisc] {
		return params, fmt.Errorf("invalid default_qdisc: %q", *params.DefaultQdisc)
	}
	if params.TCPCongestionControl != nil && !allowedCongestionControls[*params.TCPCongestionControl] {
		return params, fmt.Errorf("invalid tcp_congestion_control: %q", *params.TCPCongestionControl)
	}
	if params.RmemMax != nil && (*params.RmemMax < minBufferBytes || *params.RmemMax > maxBufferBytes) {
		return params, fmt.Errorf("rmem_max must be between %d and %d", minBufferBytes, maxBufferBytes)
	}
	if params.WmemMax != nil && (*params.WmemMax < minBufferBytes || *params.WmemMax > maxBufferBytes) {
		return params, fmt.Errorf("wmem_max must be between %d and %d", minBufferBytes, maxBufferBytes)
	}
	if params.TCPRmem != nil {
		if err := validateTCPBufferTriple("tcp_rmem", params.TCPRmem); err != nil {
			return params, err
		}
	}
	if params.TCPWmem != nil {
		if err := validateTCPBufferTriple("tcp_wmem", params.TCPWmem); err != nil {
			return params, err
		}
	}
	if params.Somaxconn != nil && (*params.Somaxconn < minSomaxconn || *params.Somaxconn > maxSomaxconn) {
		return params, fmt.Errorf("somaxconn must be between %d and %d", minSomaxconn, maxSomaxconn)
	}
	if params.TCPFastOpen != nil && (*params.TCPFastOpen < 0 || *params.TCPFastOpen > 3) {
		return params, errors.New("tcp_fastopen must be between 0 and 3")
	}
	if params.TCPMTUProbing != nil && (*params.TCPMTUProbing < 0 || *params.TCPMTUProbing > 2) {
		return params, errors.New("tcp_mtu_probing must be between 0 and 2")
	}
	if params.IPLocalPortRange != nil {
		if len(params.IPLocalPortRange) != 2 {
			return params, errors.New("ip_local_port_range must contain exactly 2 integers")
		}
		low, high := params.IPLocalPortRange[0], params.IPLocalPortRange[1]
		if low < minPortBound || high > maxPortBound || low >= high || (high-low) < minPortSpan {
			return params, fmt.Errorf("ip_local_port_range must satisfy %d <= low < high <= %d and high - low >= %d", minPortBound, maxPortBound, minPortSpan)
		}
	}
	return params, nil
}

func validateTCPBufferTriple(name string, values []int64) error {
	if len(values) != 3 {
		return fmt.Errorf("%s must contain exactly 3 integers", name)
	}
	if values[0] < minTCPBufferBytes || values[0] > values[1] || values[1] > values[2] || values[2] > maxTCPBufferBytes {
		return fmt.Errorf("%s must satisfy %d <= min <= default <= max <= %d", name, minTCPBufferBytes, maxTCPBufferBytes)
	}
	return nil
}

func optimizeNetworkWith(
	raw json.RawMessage,
	procSysRoot, sysctlDir, modulesLoadDir string,
	moduleRoots []string,
	getNofile func() (int64, int64, bool),
	loadBBR func() error,
) (NetworkOptimizeResult, error) {
	var result NetworkOptimizeResult
	params, err := parseNetworkOptimizeParams(raw)
	if err != nil {
		return result, err
	}

	cur := collectNetworkStatusFrom(procSysRoot, moduleRoots, getNofile)
	if cur == nil {
		return result, errors.New("unable to read host /proc/sys network parameters")
	}

	var errs []string
	skipCC := false
	if params.TCPCongestionControl != nil && *params.TCPCongestionControl == "bbr" {
		bbrReady := cur.TCPCongestionControl == "bbr" || slices.Contains(cur.TCPAvailableCongestionControl, "bbr")
		bbrLoadErr := ""
		if !bbrReady && cur.BBRModuleAvailable != nil && *cur.BBRModuleAvailable && loadBBR != nil {
			if err := loadBBR(); err != nil {
				bbrLoadErr = fmt.Sprintf("load tcp_bbr module: %v", err)
				errs = append(errs, bbrLoadErr)
			} else {
				if err := writePublicFile(filepath.Join(modulesLoadDir, "proxynode-bbr.conf"), []byte("tcp_bbr\n")); err != nil {
					errs = append(errs, fmt.Sprintf("persist modules-load config: %v", err))
				}
				if avail := strings.Fields(readProcSysString(procSysRoot, "net/ipv4/tcp_available_congestion_control")); slices.Contains(avail, "bbr") {
					bbrReady = true
				}
			}
		}
		if !bbrReady {
			skipCC = true
			if bbrLoadErr == "" {
				result.UnsupportedReason = "kernel does not provide tcp_bbr module (Linux >= 4.9 required)"
			}
		}
	}

	var requested []sysctlChange
	// Always set default_qdisc BEFORE tcp_congestion_control.
	if params.DefaultQdisc != nil {
		requested = append(requested, sysctlChange{
			key:     "net.core.default_qdisc",
			procRel: "net/core/default_qdisc",
			value:   *params.DefaultQdisc,
		})
	}
	if params.TCPCongestionControl != nil && !skipCC {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.tcp_congestion_control",
			procRel: "net/ipv4/tcp_congestion_control",
			value:   *params.TCPCongestionControl,
		})
	}
	if params.RmemMax != nil {
		requested = append(requested, sysctlChange{
			key:     "net.core.rmem_max",
			procRel: "net/core/rmem_max",
			value:   fmt.Sprintf("%d", *params.RmemMax),
		})
	}
	if params.WmemMax != nil {
		requested = append(requested, sysctlChange{
			key:     "net.core.wmem_max",
			procRel: "net/core/wmem_max",
			value:   fmt.Sprintf("%d", *params.WmemMax),
		})
	}
	if params.TCPRmem != nil {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.tcp_rmem",
			procRel: "net/ipv4/tcp_rmem",
			value:   fmt.Sprintf("%d %d %d", params.TCPRmem[0], params.TCPRmem[1], params.TCPRmem[2]),
		})
	}
	if params.TCPWmem != nil {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.tcp_wmem",
			procRel: "net/ipv4/tcp_wmem",
			value:   fmt.Sprintf("%d %d %d", params.TCPWmem[0], params.TCPWmem[1], params.TCPWmem[2]),
		})
	}
	if params.Somaxconn != nil {
		requested = append(requested, sysctlChange{
			key:     "net.core.somaxconn",
			procRel: "net/core/somaxconn",
			value:   fmt.Sprintf("%d", *params.Somaxconn),
		})
	}
	if params.TCPFastOpen != nil {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.tcp_fastopen",
			procRel: "net/ipv4/tcp_fastopen",
			value:   fmt.Sprintf("%d", *params.TCPFastOpen),
		})
	}
	if params.TCPMTUProbing != nil {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.tcp_mtu_probing",
			procRel: "net/ipv4/tcp_mtu_probing",
			value:   fmt.Sprintf("%d", *params.TCPMTUProbing),
		})
	}
	if params.IPLocalPortRange != nil {
		requested = append(requested, sysctlChange{
			key:     "net.ipv4.ip_local_port_range",
			procRel: "net/ipv4/ip_local_port_range",
			value:   fmt.Sprintf("%d %d", params.IPLocalPortRange[0], params.IPLocalPortRange[1]),
		})
	}

	persist := make(map[string]string, len(requested))
	for _, ch := range requested {
		path := filepath.Join(procSysRoot, filepath.FromSlash(ch.procRel))
		currentNorm := strings.Join(strings.Fields(readProcSysString(procSysRoot, ch.procRel)), " ")
		if currentNorm == ch.value {
			// Still persist matching requested values so reboot keeps the panel-specified state.
			persist[ch.key] = ch.value
			continue
		}
		if err := writeProcSysValue(path, ch.value); err != nil {
			errs = append(errs, fmt.Sprintf("write %s: %v", ch.key, err))
			continue
		}
		persist[ch.key] = ch.value
		result.ChangedKeys = append(result.ChangedKeys, ch.key)
		if ch.key == "net.core.rmem_max" || ch.key == "net.core.wmem_max" {
			result.RestartWorker = true
		}
	}

	if len(persist) > 0 {
		confPath := filepath.Join(sysctlDir, "99-proxynode-network.conf")
		if err := mergeSysctlConf(confPath, persist); err != nil {
			errs = append(errs, fmt.Sprintf("persist sysctl config: %v", err))
		}
	}

	if result.UnsupportedReason != "" {
		errs = append(errs, result.UnsupportedReason)
	}
	if len(errs) > 0 {
		return result, errors.New(strings.Join(errs, "; "))
	}
	return result, nil
}

func writeProcSysValue(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(value + "\n")
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func mergeSysctlConf(path string, updates map[string]string) error {
	merged := map[string]string{}
	existing, readErr := os.ReadFile(path)
	if readErr == nil {
		for _, line := range strings.Split(string(existing), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
				continue
			}
			key, val, ok := strings.Cut(trimmed, "=")
			if !ok {
				continue
			}
			k := strings.TrimSpace(key)
			if k != "" {
				merged[k] = strings.TrimSpace(val)
			}
		}
	} else if !os.IsNotExist(readErr) {
		return readErr
	}
	for k, v := range updates {
		merged[k] = v
	}

	var b strings.Builder
	b.WriteString("# Managed by proxynode optimize_network\n")
	seen := map[string]bool{}
	for _, k := range canonicalSysctlOrder {
		if v, ok := merged[k]; ok {
			fmt.Fprintf(&b, "%s = %s\n", k, v)
			seen[k] = true
		}
	}
	var extras []string
	for k := range merged {
		if !seen[k] {
			extras = append(extras, k)
		}
	}
	sort.Strings(extras)
	for _, k := range extras {
		fmt.Fprintf(&b, "%s = %s\n", k, merged[k])
	}
	rendered := []byte(b.String())
	if readErr == nil && bytes.Equal(existing, rendered) {
		return nil
	}
	return writePublicFile(path, rendered)
}

func writePublicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".proxynode-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
