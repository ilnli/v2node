package managed

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

const (
	maxPortHopRanges = 16
	minPortHopPort   = 1024
	maxPortHopPort   = 65535
	nftTableName     = "proxynode_porthop"
	iptablesChain    = "PROXYNODE_PORTHOP"
)

// PortHopRule redirects a set of public UDP ports to a Hysteria2 node's listening port.
type PortHopRule struct {
	NodeID     int
	ListenIP   string
	TargetPort int
	Ranges     []PortRange
}

var portHopApplier = applyPortHopping

func portIntervalsOverlap(aFrom, aTo, bFrom, bTo int) bool {
	return aFrom <= bTo && bFrom <= aTo
}

func validatePortHopRules(rules []PortHopRule) error {
	if len(rules) == 0 {
		return nil
	}
	type ownedRange struct {
		nodeID int
		from   int
		to     int
	}
	var all []ownedRange
	for _, rule := range rules {
		if rule.TargetPort < 1 || rule.TargetPort > maxPortHopPort {
			return fmt.Errorf("node %d: invalid port hopping target port %d", rule.NodeID, rule.TargetPort)
		}
		if len(rule.Ranges) == 0 || len(rule.Ranges) > maxPortHopRanges {
			return fmt.Errorf("node %d: port_hopping must contain 1 to %d ranges", rule.NodeID, maxPortHopRanges)
		}
		if rule.ListenIP != "" && net.ParseIP(rule.ListenIP) == nil {
			return fmt.Errorf("node %d: invalid port hopping listen IP %q", rule.NodeID, rule.ListenIP)
		}
		for _, r := range rule.Ranges {
			if r.From < minPortHopPort || r.To > maxPortHopPort || r.From > r.To {
				return fmt.Errorf("node %d: port_hopping range %d-%d must satisfy %d <= from <= to <= %d", rule.NodeID, r.From, r.To, minPortHopPort, maxPortHopPort)
			}
			all = append(all, ownedRange{nodeID: rule.NodeID, from: r.From, to: r.To})
		}
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if portIntervalsOverlap(all[i].from, all[i].to, all[j].from, all[j].to) {
				return fmt.Errorf("port_hopping ranges %d-%d (node %d) and %d-%d (node %d) overlap",
					all[i].from, all[i].to, all[i].nodeID, all[j].from, all[j].to, all[j].nodeID)
			}
		}
		for _, rule := range rules {
			if rule.TargetPort >= all[i].from && rule.TargetPort <= all[i].to {
				return fmt.Errorf("port_hopping range %d-%d (node %d) overlaps target UDP port %d (node %d)",
					all[i].from, all[i].to, all[i].nodeID, rule.TargetPort, rule.NodeID)
			}
		}
	}
	return nil
}

func sortedPortHopRules(rules []PortHopRule) []PortHopRule {
	out := make([]PortHopRule, len(rules))
	for i, r := range rules {
		copied := make([]PortRange, len(r.Ranges))
		copy(copied, r.Ranges)
		sort.Slice(copied, func(a, b int) bool {
			if copied[a].From != copied[b].From {
				return copied[a].From < copied[b].From
			}
			return copied[a].To < copied[b].To
		})
		out[i] = PortHopRule{
			NodeID:     r.NodeID,
			ListenIP:   r.ListenIP,
			TargetPort: r.TargetPort,
			Ranges:     copied,
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

func classifyListenIP(listenIP string) (family string, canonical string) {
	trimmed := strings.TrimSpace(listenIP)
	if trimmed == "" || trimmed == "0.0.0.0" || trimmed == "::" {
		return "any", ""
	}
	ip := net.ParseIP(trimmed)
	if ip == nil {
		return "any", ""
	}
	if v4 := ip.To4(); v4 != nil {
		if v4.IsUnspecified() {
			return "any", ""
		}
		return "v4", v4.String()
	}
	if ip.IsUnspecified() {
		return "any", ""
	}
	return "v6", ip.String()
}

func renderNftPortHopRuleset(rules []PortHopRule) string {
	if len(rules) == 0 {
		return fmt.Sprintf("add table inet %s\ndelete table inet %s\n", nftTableName, nftTableName)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %s\n", nftTableName)
	fmt.Fprintf(&b, "flush table inet %s\n", nftTableName)
	fmt.Fprintf(&b, "table inet %s {\n", nftTableName)
	b.WriteString("\tchain prerouting {\n")
	b.WriteString("\t\ttype nat hook prerouting priority dstnat; policy accept;\n")
	for _, rule := range sortedPortHopRules(rules) {
		family, ip := classifyListenIP(rule.ListenIP)
		prefix := ""
		if family == "v4" {
			prefix = "ip daddr " + ip + " "
		} else if family == "v6" {
			prefix = "ip6 daddr " + ip + " "
		}
		for _, r := range rule.Ranges {
			dport := fmt.Sprintf("%d", r.From)
			if r.From != r.To {
				dport = fmt.Sprintf("%d-%d", r.From, r.To)
			}
			fmt.Fprintf(&b, "\t\t%sudp dport %s redirect to :%d\n", prefix, dport, rule.TargetPort)
		}
	}
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	return b.String()
}

func renderIPTablesPortHopArgs(rules []PortHopRule) (v4 [][]string, v6 [][]string) {
	for _, rule := range sortedPortHopRules(rules) {
		family, ip := classifyListenIP(rule.ListenIP)
		for _, r := range rule.Ranges {
			dport := fmt.Sprintf("%d", r.From)
			if r.From != r.To {
				dport = fmt.Sprintf("%d:%d", r.From, r.To)
			}
			base := []string{"-t", "nat", "-A", iptablesChain}
			if family == "v4" || family == "any" {
				args := append([]string(nil), base...)
				if family == "v4" {
					args = append(args, "-d", ip)
				}
				args = append(args, "-p", "udp", "--dport", dport, "-j", "REDIRECT", "--to-ports", fmt.Sprintf("%d", rule.TargetPort))
				v4 = append(v4, args)
			}
			if family == "v6" || family == "any" {
				args := append([]string(nil), base...)
				if family == "v6" {
					args = append(args, "-d", ip)
				}
				args = append(args, "-p", "udp", "--dport", dport, "-j", "REDIRECT", "--to-ports", fmt.Sprintf("%d", rule.TargetPort))
				v6 = append(v6, args)
			}
		}
	}
	return v4, v6
}
