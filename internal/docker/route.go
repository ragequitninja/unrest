package docker

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"
)

var tunnel = regexp.MustCompile(`(?m)^Network:0="([0-9./]+)"`)

// route tells a container just started that has an address of its own on the
// LAN the way to the networks of this server's WireGuard tunnels, as Unraid
// does each time it starts one. Without it the container can't be reached
// through a tunnel until it is started from the Docker page.
func route(ctx context.Context, pid int, network string) {
	if !slices.Contains([]string{"br0", "bond0", "eth0", "wlan0"}, network) {
		return
	}
	cfgs, _ := filepath.Glob("/etc/wireguard/wg*.cfg")
	via := address(network)
	if via == "" {
		return
	}
	for _, cfg := range cfgs {
		b, err := os.ReadFile(cfg)
		if err != nil {
			continue
		}
		if m := tunnel.FindSubmatch(b); m != nil {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			// It fails when the route is there already.
			_ = exec.CommandContext(ctx, "nsenter", "-n", "-t", strconv.Itoa(pid), "ip", "-4", "route", "add", string(m[1]), "via", via).Run()
			cancel()
		}
	}
}

// address is this server's IPv4 address on an interface.
func address(name string) string {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	as, _ := i.Addrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			return n.IP.String()
		}
	}
	return ""
}
