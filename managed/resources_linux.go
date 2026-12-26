//go:build linux

package managed

import "runtime"

func collectHostResources() *HostResources {
	return collectHostResourcesFrom("/proc/meminfo", runtime.NumCPU())
}
