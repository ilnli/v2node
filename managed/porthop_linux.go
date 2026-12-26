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
	portHopMu         sync.Mutex
	portHopInstalled  bool
	portHopBackend    string
	portHopCmdTimeout = 30 * time.Second
	portHopLookPath   = exec.LookPath
	portHopRunner     = runPortHopCmd
)

func runPortHopCmd(stdin string, name string, args ...string) error {
	timeout := portHopCmdTimeout
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if msg != "" {
				return fmt.Errorf("%s: timed out after %s (%s)", name, timeout, msg)
			}
			return fmt.Errorf("%s: timed out after %s", name, timeout)
		}
		if msg != "" {
			return fmt.Errorf("%s: %s", name, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func clearIPTablesChain(bin string) error {
	if _, err := portHopLookPath(bin); err != nil {
		return nil
	}
	// Remove jump from PREROUTING if present, then flush and delete our dedicated chain.
	for portHopRunner("", bin, "-t", "nat", "-D", "PREROUTING", "-j", iptablesChain) == nil {
	}
	_ = portHopRunner("", bin, "-t", "nat", "-F", iptablesChain)
	_ = portHopRunner("", bin, "-t", "nat", "-X", iptablesChain)
	return nil
}

func applyIPTablesRules(bin string, rules [][]string) error {
	if _, err := portHopLookPath(bin); err != nil {
		if len(rules) == 0 {
			return nil
		}
		return fmt.Errorf("%s not found", bin)
	}
	if len(rules) == 0 {
		return clearIPTablesChain(bin)
	}
	if err := portHopRunner("", bin, "-t", "nat", "-N", iptablesChain); err != nil {
		// Ignore "Chain already exists".
		if !strings.Contains(strings.ToLower(err.Error()), "already exists") {
			return err
		}
	}
	if err := portHopRunner("", bin, "-t", "nat", "-F", iptablesChain); err != nil {
		return err
	}
	if err := portHopRunner("", bin, "-t", "nat", "-C", "PREROUTING", "-j", iptablesChain); err != nil {
		if err := portHopRunner("", bin, "-t", "nat", "-A", "PREROUTING", "-j", iptablesChain); err != nil {
			return err
		}
	}
	for _, args := range rules {
		if err := portHopRunner("", bin, args...); err != nil {
			return err
		}
	}
	return nil
}

func applyIPTablesBackend(rules []PortHopRule) error {
	v4, v6 := renderIPTablesPortHopArgs(rules)
	if len(v4) > 0 {
		if err := applyIPTablesRules("iptables", v4); err != nil {
			return err
		}
	} else {
		_ = clearIPTablesChain("iptables")
	}
	if len(v6) > 0 {
		if _, err := portHopLookPath("ip6tables"); err == nil {
			if err := applyIPTablesRules("ip6tables", v6); err != nil {
				return err
			}
		}
	} else {
		_ = clearIPTablesChain("ip6tables")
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
			if err := portHopRunner(renderNftPortHopRuleset(nil), "nft", "-f", "-"); err != nil {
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

	if _, err := portHopLookPath("nft"); err == nil {
		nftErr := portHopRunner(renderNftPortHopRuleset(rules), "nft", "-f", "-")
		if nftErr == nil {
			if portHopBackend == "iptables" {
				_ = clearIPTablesChain("iptables")
				_ = clearIPTablesChain("ip6tables")
			}
			portHopInstalled = true
			portHopBackend = "nft"
			return nil
		}
		if _, iptLookErr := portHopLookPath("iptables"); iptLookErr == nil {
			if iptErr := applyIPTablesBackend(rules); iptErr == nil {
				if portHopBackend == "nft" {
					_ = portHopRunner(renderNftPortHopRuleset(nil), "nft", "-f", "-")
				}
				portHopInstalled = true
				portHopBackend = "iptables"
				return nil
			} else {
				return fmt.Errorf("nft failed (%v); iptables fallback failed (%v)", nftErr, iptErr)
			}
		}
		return nftErr
	}

	if _, err := portHopLookPath("iptables"); err == nil {
		if err := applyIPTablesBackend(rules); err != nil {
			return err
		}
		portHopInstalled = true
		portHopBackend = "iptables"
		return nil
	}

	return errors.New("neither nft nor iptables is available for hysteria2 port hopping")
}
