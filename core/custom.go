package core

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/audit"
	"github.com/xtls/xray-core/app/dns"
	"github.com/xtls/xray-core/app/router"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	coreConf "github.com/xtls/xray-core/infra/conf"
)

// hasPublicIPv6 checks if the machine has a public IPv6 address
func hasPublicIPv6() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipNet.IP
		// Check if it's IPv6, not loopback, not link-local, not private/ULA
		if ip.To4() == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

func hasOutboundWithTag(list []*core.OutboundHandlerConfig, tag string) bool {
	for _, o := range list {
		if o != nil && o.Tag == tag {
			return true
		}
	}
	return false
}

func blockRuleTag(node string, position int, route panel.Route) string {
	label := map[string]string{"block": "域名", "block_ip": "IP", "block_port": "端口", "protocol": "协议"}[route.Action]
	reason := label + " 拦截规则"
	if route.Id > 0 {
		reason += fmt.Sprintf(" #%d", route.Id)
	}
	reason += "：" + strings.Join(route.Match, ", ")
	return audit.BlockRuleTag(node, position, reason)
}

func GetCustomConfig(infos []*panel.NodeInfo) (*dns.Config, []*core.OutboundHandlerConfig, *router.Config, error) {
	//dns
	queryStrategy := "UseIPv4v6"
	if !hasPublicIPv6() {
		queryStrategy = "UseIPv4"
	}
	coreDnsConfig := &coreConf.DNSConfig{
		Servers: []*coreConf.NameServerConfig{
			{
				Address: &coreConf.Address{
					Address: xnet.ParseAddress("localhost"),
				},
			},
		},
		QueryStrategy: queryStrategy,
	}
	//outbound
	defaultoutbound, _ := buildDefaultOutbound(queryStrategy)
	coreOutboundConfig := append([]*core.OutboundHandlerConfig{}, defaultoutbound)
	block, _ := buildBlockOutbound()
	coreOutboundConfig = append(coreOutboundConfig, block)
	dns, _ := buildDnsOutbound()
	coreOutboundConfig = append(coreOutboundConfig, dns)

	//route
	domainStrategy := "AsIs"
	dnsRule, _ := json.Marshal(map[string]interface{}{
		"port":        "53",
		"network":     "udp",
		"outboundTag": "dns_out",
	})
	coreRouterConfig := &coreConf.RouterConfig{
		RuleList:       []json.RawMessage{},
		DomainStrategy: &domainStrategy,
	}

	// Destination denies must run before DNS interception and forwarding rules.
	// IPOnDemand resolves domain targets before an IP rule can be bypassed by a
	// catch-all default outbound. No source-IP condition is introduced.
	for _, info := range infos {
		for i, route := range info.Common.Routes {
			if route.Action != "block_ip" || len(route.Match) == 0 {
				continue
			}
			domainStrategy = "IPOnDemand"
			raw, err := json.Marshal(map[string]interface{}{
				"inboundTag": info.Tag, "ip": route.Match, "outboundTag": "block",
				"ruleTag": blockRuleTag(info.Tag, i, route),
			})
			if err != nil {
				return nil, nil, nil, err
			}
			coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, raw)
		}
	}
	coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, dnsRule)

	for _, info := range infos {
		ips := blockedIPs(info)
		if len(info.Common.Routes) == 0 {
			continue
		}
		for i, route := range info.Common.Routes {
			switch route.Action {
			case "dns":
				if route.ActionValue == nil {
					continue
				}
				server := &coreConf.NameServerConfig{
					Address: &coreConf.Address{
						Address: xnet.ParseAddress(*route.ActionValue),
					},
				}
				if len(route.Match) != 0 {
					server.Domains = route.Match
					server.SkipFallback = true
				}
				coreDnsConfig.Servers = append(coreDnsConfig.Servers, server)
			case "block":
				rule := map[string]interface{}{
					"ruleTag":     blockRuleTag(info.Tag, i, route),
					"inboundTag":  info.Tag,
					"domain":      route.Match,
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "block_ip":
				// Already installed as a priority destination deny above.
				continue
			case "block_port":
				rule := map[string]interface{}{
					"ruleTag":     blockRuleTag(info.Tag, i, route),
					"inboundTag":  info.Tag,
					"port":        strings.Join(route.Match, ","),
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "protocol":
				rule := map[string]interface{}{
					"ruleTag":     blockRuleTag(info.Tag, i, route),
					"inboundTag":  info.Tag,
					"protocol":    route.Match,
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "route":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				if err := guardDirectOutbound(outbound, info, ips); err != nil {
					return nil, nil, nil, err
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"domain":      route.Match,
					"outboundTag": outbound.Tag,
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
				if hasOutboundWithTag(coreOutboundConfig, outbound.Tag) {
					continue
				}
				custom_outbound, err := outbound.Build()
				if err != nil {
					log.WithError(err).WithField("outbound", outbound.Tag).Error("Failed to build outbound")
					continue
				}
				coreOutboundConfig = append(coreOutboundConfig, custom_outbound)
			case "route_ip":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				if err := guardDirectOutbound(outbound, info, ips); err != nil {
					return nil, nil, nil, err
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"ip":          route.Match,
					"outboundTag": outbound.Tag,
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
				if hasOutboundWithTag(coreOutboundConfig, outbound.Tag) {
					continue
				}
				custom_outbound, err := outbound.Build()
				if err != nil {
					log.WithError(err).WithField("outbound", outbound.Tag).Error("Failed to build outbound")
					continue
				}
				coreOutboundConfig = append(coreOutboundConfig, custom_outbound)
			case "default_out":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				if err := guardDirectOutbound(outbound, info, ips); err != nil {
					return nil, nil, nil, err
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"network":     "tcp,udp",
					"outboundTag": outbound.Tag,
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
				if hasOutboundWithTag(coreOutboundConfig, outbound.Tag) {
					continue
				}
				custom_outbound, err := outbound.Build()
				if err != nil {
					log.WithError(err).WithField("outbound", outbound.Tag).Error("Failed to build outbound")
					continue
				}
				coreOutboundConfig = append(coreOutboundConfig, custom_outbound)
			default:
				continue
			}
		}
		if len(ips) > 0 {
			outbound := &coreConf.OutboundDetourConfig{
				Tag:      "Default",
				Protocol: "freedom",
				StreamSetting: &coreConf.StreamConfig{
					SocketSettings: &coreConf.SocketConfig{
						DomainStrategy: queryStrategy,
					},
				},
			}
			if err := guardDirectOutbound(outbound, info, ips); err != nil {
				return nil, nil, nil, err
			}
			outbound.Tag = "deny-ip-default/" + info.Tag
			built, err := outbound.Build()
			if err != nil {
				return nil, nil, nil, err
			}
			coreOutboundConfig = append(coreOutboundConfig, built)
			raw, err := json.Marshal(map[string]interface{}{
				"inboundTag": info.Tag, "network": "tcp,udp", "outboundTag": outbound.Tag,
			})
			if err != nil {
				return nil, nil, nil, err
			}
			coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, raw)
		}
	}
	DnsConfig, err := coreDnsConfig.Build()
	if err != nil {
		return nil, nil, nil, err
	}
	RouterConfig, err := coreRouterConfig.Build()
	if err != nil {
		return nil, nil, nil, err
	}
	return DnsConfig, coreOutboundConfig, RouterConfig, nil
}
