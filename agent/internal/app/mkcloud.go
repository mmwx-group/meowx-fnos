package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"sort"
	"strings"
)

func (a *App) reportMkcloud(ctx context.Context, timer bool) {
	args := []string{"mkcloud", "report"}
	if timer {
		args = append(args, "--timer")
	}
	if _, err := a.Core.Panel(ctx, args...); err != nil {
		a.Log.Add("agent", "Mkcloud 白名单上报失败："+err.Error())
	}
}

// Monitor only local routes and interface addresses. Even on a router with an
// unchanged LAN address the normal ten-minute timer still catches a WAN change.
func outboundNetwork() string {
	var keys []string
	if routes, err := os.ReadFile("/proc/net/route"); err == nil {
		for _, line := range strings.Split(string(routes), "\n") {
			f := strings.Fields(line)
			if len(f) > 7 && f[1] == "00000000" && f[7] == "00000000" {
				keys = append(keys, f[0]+"/"+f[2]+"/"+f[6])
			}
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			if v, ok := addr.(*net.IPNet); ok && v.IP.To4() != nil && v.IP.IsGlobalUnicast() {
				keys = append(keys, v.String())
			}
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, "|")
}

func mkcloudNeedsRetry(previous, current, path string) bool {
	if current != "" && current != previous {
		return true
	}
	data, err := os.ReadFile(path)
	var products map[string]struct {
		Retry bool `json:"retry"`
	}
	if err != nil || json.Unmarshal(data, &products) != nil {
		return true
	}
	for _, p := range products {
		if p.Retry {
			return true
		}
	}
	return false
}
