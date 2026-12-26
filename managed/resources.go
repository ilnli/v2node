package managed

import (
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	maxMeminfoBytes  = 65536
	mibBytes         = int64(1024 * 1024)
	lowMemUpperBytes = 1536 * mibBytes
	midMemUpperBytes = 4096 * mibBytes
	minWorkerLimit   = 192 * mibBytes
)

// HostResources captures read-only host CPU/memory/swap specs and derived worker memory limit.
type HostResources struct {
	CPUCores            int   `json:"cpu_cores,omitempty"`
	MemTotalBytes       int64 `json:"mem_total_bytes,omitempty"`
	MemAvailableBytes   int64 `json:"mem_available_bytes,omitempty"`
	SwapTotalBytes      int64 `json:"swap_total_bytes,omitempty"`
	SwapFreeBytes       int64 `json:"swap_free_bytes,omitempty"`
	WorkerMemLimitBytes int64 `json:"worker_mem_limit_bytes,omitempty"`
}

var hostResourcesCollector = collectHostResources
var workerMemLimitProvider = func() int64 { return computeWorkerMemLimit(hostResourcesCollector()) }

func computeWorkerMemLimit(res *HostResources) int64 {
	if res == nil || res.MemTotalBytes <= 0 || res.MemTotalBytes > midMemUpperBytes {
		return 0
	}
	var limit int64
	if res.MemTotalBytes <= lowMemUpperBytes {
		limit = (res.MemTotalBytes * 38) / 100
		if limit < minWorkerLimit {
			ceil := (res.MemTotalBytes * 60) / 100
			if ceil < minWorkerLimit {
				limit = ceil
			} else {
				limit = minWorkerLimit
			}
		}
	} else {
		limit = (res.MemTotalBytes * 50) / 100
	}
	return (limit / mibBytes) * mibBytes
}

func collectHostResourcesFrom(meminfoPath string, cpuCores int) *HostResources {
	res := &HostResources{}
	if cpuCores > 0 {
		res.CPUCores = cpuCores
	}
	if meminfoPath != "" {
		if f, err := os.Open(meminfoPath); err == nil {
			defer f.Close()
			if buf, err := io.ReadAll(io.LimitReader(f, maxMeminfoBytes)); err == nil {
				var memAvailSet, memFreeSet bool
				var memFree, buffers, cached int64
				for _, line := range strings.Split(string(buf), "\n") {
					key, rest, ok := strings.Cut(line, ":")
					if !ok {
						continue
					}
					fields := strings.Fields(rest)
					if len(fields) == 0 {
						continue
					}
					kb, err := strconv.ParseInt(fields[0], 10, 64)
					if err != nil || kb < 0 || kb > maxNofileLimit/1024 {
						continue
					}
					val := kb * 1024
					switch strings.TrimSpace(key) {
					case "MemTotal":
						res.MemTotalBytes = val
					case "MemAvailable":
						res.MemAvailableBytes = val
						memAvailSet = true
					case "MemFree":
						memFree = val
						memFreeSet = true
					case "Buffers":
						buffers = val
					case "Cached":
						cached = val
					case "SwapTotal":
						res.SwapTotalBytes = val
					case "SwapFree":
						res.SwapFreeBytes = val
					}
				}
				if !memAvailSet && memFreeSet {
					est := memFree + buffers + cached
					if res.MemTotalBytes > 0 && est > res.MemTotalBytes {
						est = res.MemTotalBytes
					}
					res.MemAvailableBytes = est
				}
			}
		}
	}
	if res.CPUCores <= 0 && res.MemTotalBytes <= 0 {
		return nil
	}
	res.WorkerMemLimitBytes = computeWorkerMemLimit(res)
	return res
}
