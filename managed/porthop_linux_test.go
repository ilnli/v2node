//go:build linux

package managed

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunPortHopCmdReportsTimeoutDistinctly(t *testing.T) {
	orig := portHopCmdTimeout
	portHopCmdTimeout = 100 * time.Millisecond
	t.Cleanup(func() { portHopCmdTimeout = orig })

	err := runPortHopCmd("", "sh", "-c", "sleep 2")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out after") {
		t.Fatalf("expected timed out message, got %v", err)
	}
}

func TestApplyPortHoppingFallbackAndNoIPTables(t *testing.T) {
	origLookPath := portHopLookPath
	origRunner := portHopRunner
	origInstalled, origBackend := portHopInstalled, portHopBackend
	t.Cleanup(func() {
		portHopLookPath = origLookPath
		portHopRunner = origRunner
		portHopInstalled = origInstalled
		portHopBackend = origBackend
	})

	rules := []PortHopRule{{NodeID: 1, ListenIP: "0.0.0.0", TargetPort: 2083, Ranges: []PortRange{{From: 31400, To: 31599}}}}

	// nft fails and iptables exists -> falls back cleanly to iptables.
	portHopInstalled, portHopBackend = false, ""
	var cmds []string
	portHopLookPath = func(bin string) (string, error) {
		if bin == "nft" || bin == "iptables" || bin == "ip6tables" {
			return "/usr/sbin/" + bin, nil
		}
		return "", errors.New("not found")
	}
	portHopRunner = func(_ string, name string, _ ...string) error {
		cmds = append(cmds, name)
		if name == "nft" {
			return errors.New("nft: timed out after 30s")
		}
		return nil
	}
	if err := applyPortHopping(rules); err != nil {
		t.Fatalf("expected iptables fallback to succeed, got %v", err)
	}
	if !portHopInstalled || portHopBackend != "iptables" {
		t.Fatalf("expected backend=iptables, got installed=%v backend=%q", portHopInstalled, portHopBackend)
	}
	if len(cmds) < 2 || cmds[0] != "nft" {
		t.Fatalf("expected nft attempted first then iptables, got %v", cmds)
	}

	// nft fails and iptables is absent -> returns original nft error directly.
	portHopInstalled, portHopBackend = false, ""
	portHopLookPath = func(bin string) (string, error) {
		if bin == "nft" {
			return "/usr/sbin/nft", nil
		}
		return "", errors.New("not found")
	}
	err := applyPortHopping(rules)
	if err == nil || err.Error() != "nft: timed out after 30s" {
		t.Fatalf("expected direct nft error, got %v", err)
	}
}
