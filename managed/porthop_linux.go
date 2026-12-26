//go:build linux

package managed

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	portHopMu        sync.Mutex
	portHopInstalled bool
	portHopBackend   string
)

func runPortHopCmd(stdin string, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s: %s", name, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func clearIPTablesChain(bin string) error {
	if _, err := exec.LookPath(bin); err != nil {
		return nil
	}
	// Remove jump from PREROUTING if present, then flush and delete our dedicated chain.
	for runPortHopCmd("", bin, "-t", "nat", "-D", "PREROUTING", "-j", iptablesChain) == nil {
	}
	_ = runPortHopCmd("", bin, "-t", "nat", "-F", iptablesChain)
	_ = runPortHopCmd("", bin, "-t", "nat", "-X", iptablesChain)
	return nil
}

func applyIPTablesRules(bin string, rules [][]string) error {
	if _, err := exec.LookPath(bin); err != nil {
		if len(rules) == 0 {
			return nil
		}
		return fmt.Errorf("%s not found", bin)
	}
	if len(rules) == 0 {
		return clearIPTablesChain(bin)
	}
	if err := runPortHopCmd("", bin, "-t", "nat", "-N", iptablesChain); err != nil {
		// Ignore "Chain already exists".
		if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return err
		}
	}
	if err := runPortHopCmd("", bin, "-t", "nat", "-F", iptablesChain); err != nil {
		return err
	}
	if err := runPortHopCmd("", bin, "-t", "nat", "-C", "PREROUTING", "-j", iptablesChain); err != nil {
		if err := runPortHopCmd("", bin, "-t", "nat", "-A", "PREROUTING", "-j", iptablesChain); err != nil {
			return err
		}
	}
	for _, args := range rules {
		if err := runPortHopCmd("", bin, args...); err != nil {
			return err
		}
	}
	return nil
}

func applyPortHopping(rules []PortHopRule) error {
	portHopMu.Lock()
	defer portHopMu.Unlock()

	if len(rules) == 0 {
		if !portHopInstalled {
			// Pure no-op when no rules were installed in this process (safe for non-root CI).
			return nil
		}
		var errs []string
		switch portHopBackend {
		case "nft":
			if err := runPortHopCmd(renderNftPortHopRuleset(nil), "nft", "-f", "-"); err != nil {
				errs = append(errs, err.Error())
			}
		case "iptables":
			if err := clearIPTablesChain("iptables"); err != nil {
				errs = append(errs, err.Error())
			}
			if err := clearIPTablesChain("ip6tables"); err != nil {
				errs = append(errs, err.Error())
			}
		}
		if len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
		portHopInstalled = false
		portHopBackend = ""
		return nil
	}

	if err := validatePortHopRules(rules); err != nil {
		return err
	}

	if _, err := exec.LookPath("nft"); err == nil {
		if err := runPortHopCmd(renderNftPortHopRuleset(rules), "nft", "-f", "-"); err != nil {
			return err
		}
		portHopInstalled = true
		portHopBackend = "nft"
		return nil
	}

	if _, err := exec.LookPath("iptables"); err == nil {
		v4, v6 := renderIPTablesPortHopArgs(rules)
		if len(v4) > 0 {
			if err := applyIPTablesRules("iptables", v4); err != nil {
				return err
			}
		} else {
			_ = clearIPTablesChain("iptables")
		}
		if len(v6) > 0 {
			if _, err := exec.LookPath("ip6tables"); err == nil {
				if err := applyIPTablesRules("ip6tables", v6); err != nil {
					return err
				}
			}
		} else {
			_ = clearIPTablesChain("ip6tables")
		}
		portHopInstalled = true
		portHopBackend = "iptables"
		return nil
	}

	return errors.New("neither nft nor iptables is available for hysteria2 port hopping")
}
