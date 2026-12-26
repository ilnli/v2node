//go:build linux

package managed

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func collectNetworkStatus() *NetworkStatus {
	return collectNetworkStatusFrom("/proc/sys", []string{"/lib/modules", "/usr/lib/modules"}, getNofileLimit)
}

func optimizeNetwork(raw json.RawMessage) (NetworkOptimizeResult, error) {
	return optimizeNetworkWith(
		raw,
		"/proc/sys",
		"/etc/sysctl.d",
		"/etc/modules-load.d",
		[]string{"/lib/modules", "/usr/lib/modules"},
		getNofileLimit,
		loadBBRModule,
	)
}

func loadBBRModule() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "modprobe", "tcp_bbr").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func getNofileLimit() (int64, int64, bool) {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return 0, 0, false
	}
	soft := int64(maxNofileLimit)
	if lim.Cur < uint64(maxNofileLimit) {
		soft = int64(lim.Cur)
	}
	hard := int64(maxNofileLimit)
	if lim.Max < uint64(maxNofileLimit) {
		hard = int64(lim.Max)
	}
	return soft, hard, true
}
