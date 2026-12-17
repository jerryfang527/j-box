package wanexit

import (
	"context"
	"net"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// nonWANPrefixes lists interface name prefixes that are never physical WAN
// uplinks (loopback, container/virtual bridges, tunnels, VPN overlays,
// macOS virtual interfaces, etc.).
var nonWANPrefixes = []string{
	"lo",
	"docker",
	"veth",
	"br",
	"virbr",
	"bridge",
	"tun",
	"utun",
	"tap",
	"tailscale",
	"ts",
	"wg",
	"zt",
	"vmnet",
	"vboxnet",
	"awdl",
	"llw",
	"anpi",
	"ap",
	"p2p",
	"gif",
	"stf",
	"fw",
	"cni",
	"flannel",
	"kube",
	"podman",
	"lxc",
	"lxd",
	"dummy",
	"vxlan",
	"vnet",
	"geneve",
	"sit",
	"ip6tnl",
	"ipip",
	"nfl",
	"ham",
	"bluetooth",
	"bnep",
	"bond",
}

// isWANInterface reports whether name looks like a physical/WAN interface.
func isWANInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	for _, p := range nonWANPrefixes {
		if strings.HasPrefix(n, p) {
			return false
		}
	}
	return true
}

type defaultRoute struct {
	Dev     string
	Gateway string
	Metric  int
}

// defaultDiscover enumerates local network interfaces, filters out virtual
// interfaces, and on Linux augments them with default-route gateway/metric.
func defaultDiscover(ctx context.Context) (DiscoveryResult, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return DiscoveryResult{}, err
	}

	result := DiscoveryResult{Interfaces: []InterfaceInfo{}}
	for _, iface := range ifaces {
		if !isWANInterface(iface.Name) {
			continue
		}
		item := InterfaceInfo{
			Name:    iface.Name,
			MAC:     iface.HardwareAddr.String(),
			Up:      iface.Flags&net.FlagUp != 0,
			Running: iface.Flags&net.FlagRunning != 0,
		}
		addrs, err := iface.Addrs()
		if err == nil {
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok || ipNet.IP == nil {
					continue
				}
				if v4 := ipNet.IP.To4(); v4 != nil {
					item.IPv4 = append(item.IPv4, ipNet.String())
				} else {
					item.IPv6 = append(item.IPv6, ipNet.String())
				}
			}
		}
		result.Interfaces = append(result.Interfaces, item)
	}

	if runtime.GOOS == "linux" {
		routes := discoverDefaultRoutes(ctx)
		if len(routes) > 0 {
			byDev := map[string]defaultRoute{}
			for _, r := range routes {
				if cur, ok := byDev[r.Dev]; !ok || routeLess(r, cur) {
					byDev[r.Dev] = r
				}
			}
			for i := range result.Interfaces {
				if r, ok := byDev[result.Interfaces[i].Name]; ok {
					result.Interfaces[i].Gateway = r.Gateway
					result.Interfaces[i].Metric = r.Metric
				}
			}
			best := routes[0]
			for _, r := range routes[1:] {
				if routeLess(r, best) {
					best = r
				}
			}
			result.DefaultWan = best.Dev
			result.DefaultGateway = best.Gateway
		}
	}

	sortInterfacesDeterministic(result.Interfaces)
	return result, nil
}

func routeLess(a, b defaultRoute) bool {
	ma, mb := a.Metric, b.Metric
	if ma <= 0 {
		ma = 1 << 30
	}
	if mb <= 0 {
		mb = 1 << 30
	}
	if ma != mb {
		return ma < mb
	}
	return a.Dev < b.Dev
}

// discoverDefaultRoutes parses `ip -4 route show default` with a 5s timeout.
func discoverDefaultRoutes(ctx context.Context) []defaultRoute {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ip", "-4", "route", "show", "default").Output()
	if err != nil {
		return nil
	}
	routes := []defaultRoute{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		var r defaultRoute
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "via":
				if i+1 < len(fields) {
					r.Gateway = fields[i+1]
				}
			case "dev":
				if i+1 < len(fields) {
					r.Dev = fields[i+1]
				}
			case "metric":
				if i+1 < len(fields) {
					if v, err := strconv.Atoi(fields[i+1]); err == nil {
						r.Metric = v
					}
				}
			}
		}
		if r.Dev != "" {
			routes = append(routes, r)
		}
	}
	sort.SliceStable(routes, func(i, j int) bool { return routeLess(routes[i], routes[j]) })
	return routes
}
