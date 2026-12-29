package handlers

import (
	"net"
	"net/http"
	"os"
	"strings"
)

// cloudflareRanges are Cloudflare's published edge addresses
// (https://www.cloudflare.com/ips/, checked December 2026).
var cloudflareRanges = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
	"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

// forwarderNets are the proxies whose X-Forwarded-For entries are believed:
// TRUSTED_PROXY_CIDRS (the TLS proxy in front of the forum) plus Cloudflare's
// edge when BEHIND_CLOUDFLARE=1.
func forwarderNets() []*net.IPNet {
	list := strings.Split(os.Getenv("TRUSTED_PROXY_CIDRS"), ",")
	if os.Getenv("BEHIND_CLOUDFLARE") == "1" {
		list = append(list, cloudflareRanges...)
	}
	var nets []*net.IPNet
	for _, cidr := range list {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(cidr)); err == nil {
			nets = append(nets, n)
		}
	}
	return nets
}

func isForwarder(ip net.IP) bool {
	for _, n := range forwarderNets() {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ClientIP is the visitor's address. Behind a trusted proxy it walks
// X-Forwarded-For from the right and returns the first address that is not
// itself a trusted proxy, so a visitor cannot pick their own address by
// sending the header. Otherwise it is the address of the connection.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil || !trustedProxy(r) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(hops[i]))
		if ip == nil {
			break
		}
		if !isForwarder(ip) {
			return ip.String()
		}
	}
	return host
}
