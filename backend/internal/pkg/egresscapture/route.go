package egresscapture

import (
	"context"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

var natIPv4, _ = netip.ParseAddr(strings.TrimSpace(os.Getenv("SUB2API_EGRESS_NAT_IPV4")))
var natGateway = strings.TrimSpace(os.Getenv("SUB2API_EGRESS_NAT_GATEWAY_ID"))

// NetworkRoute records source IP evidence separately from the upstream peer.
type NetworkRoute struct {
	Kind         string `json:"kind"`
	PublicIP     string `json:"public_ip,omitempty"`
	Evidence     string `json:"evidence"`
	NATGatewayID string `json:"nat_gateway_id,omitempty"`
	PeerIP       string `json:"peer_ip,omitempty"`
	ProxyScheme  string `json:"proxy_scheme,omitempty"`
	ProxyHost    string `json:"proxy_host,omitempty"`
}

type RouteTrace struct {
	mu    sync.Mutex
	route NetworkRoute
	wrote atomic.Bool
}

// TraceNetworkRoute also works for the HTTP upgrade used to establish WebSockets.
func TraceNetworkRoute(ctx context.Context, target, proxyURL string, useEnvironmentProxy bool) (context.Context, *RouteTrace) {
	trace := &RouteTrace{route: NetworkRoute{Kind: "direct", Evidence: "peer_unobserved"}}
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" && useEnvironmentProxy {
		if parsed, err := url.Parse(target); err == nil {
			if parsed.Scheme == "wss" {
				parsed.Scheme = "https"
			} else if parsed.Scheme == "ws" {
				parsed.Scheme = "http"
			}
			if proxy, err := http.ProxyFromEnvironment(&http.Request{URL: parsed}); err == nil && proxy != nil {
				proxyURL = proxy.String()
			}
		}
	}
	if proxyURL != "" {
		trace.route = NetworkRoute{Kind: "proxy", Evidence: "proxy_exit_unobserved"}
		if parsed, err := url.Parse(proxyURL); err == nil {
			trace.route.ProxyScheme = parsed.Scheme
			trace.route.ProxyHost = parsed.Hostname()
		}
	}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if info.Conn != nil {
				trace.observePeer(info.Conn.RemoteAddr())
			}
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				trace.wrote.Store(true)
			}
		},
	}), trace
}

func (t *RouteTrace) observePeer(addr net.Addr) {
	if addr == nil {
		return
	}
	peer, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return
	}
	ip := peer.Addr().Unmap()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.route.PeerIP = ip.String()
	if t.route.Kind != "direct" {
		return
	}
	t.route.PublicIP, t.route.NATGatewayID = "", ""
	t.route.Evidence = "direct_peer_only"
	if publicIPv4(ip) && publicIPv4(natIPv4) && strings.HasPrefix(natGateway, "nat-") {
		t.route.PublicIP, t.route.NATGatewayID = natIPv4.String(), natGateway
		t.route.Evidence = "aws_nat_ipv4_route"
	}
}

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

func publicIPv4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !carrierNAT.Contains(ip)
}

func (t *RouteTrace) Snapshot() NetworkRoute {
	if t == nil {
		return NetworkRoute{Kind: "unknown", Evidence: "transport_route_unobserved"}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.route
}
