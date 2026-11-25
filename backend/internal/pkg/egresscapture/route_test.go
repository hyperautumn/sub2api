package egresscapture

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNetworkRouteDistinguishesNATFromProxyAndPrivatePeer(t *testing.T) {
	oldIP, oldGateway := natIPv4, natGateway
	natIPv4, natGateway = netip.MustParseAddr("203.0.113.4"), "nat-test"
	t.Cleanup(func() { natIPv4, natGateway = oldIP, oldGateway })
	for _, test := range []struct {
		name, peer, proxy, wantIP, wantEvidence string
	}{
		{"public IPv4", "198.51.100.4", "", "203.0.113.4", "aws_nat_ipv4_route"},
		{"private peer", "10.2.0.4", "", "", "direct_peer_only"},
		{"IPv6 peer", "2001:db8::4", "", "", "direct_peer_only"},
		{"proxy", "198.51.100.4", "socks5://user:secret@proxy.example:1080", "", "proxy_exit_unobserved"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, trace := TraceNetworkRoute(context.Background(), "https://upstream.example", test.proxy, false)
			trace.observePeer(&net.TCPAddr{IP: net.ParseIP(test.peer), Port: 443})
			route := trace.Snapshot()
			if route.PublicIP != test.wantIP || route.Evidence != test.wantEvidence || route.PeerIP != test.peer {
				t.Fatalf("unexpected route: %#v", route)
			}
			if test.proxy != "" && route.ProxyHost != "proxy.example" {
				t.Fatalf("unexpected proxy host: %q", route.ProxyHost)
			}
		})
	}
}

func TestWebSocketHandshakeRouteUsesActualConnection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err == nil {
			defer conn.CloseNow()
			conn.Read(r.Context())
		}
	}))
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ctx, trace := TraceNetworkRoute(ctx, target, "", true)
	conn, _, err := websocket.Dial(ctx, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	route := trace.Snapshot()
	if !trace.wrote.Load() || route.PeerIP != "127.0.0.1" || route.PublicIP != "" || route.Evidence != "direct_peer_only" {
		t.Fatalf("unexpected WebSocket route: %#v", route)
	}
}
