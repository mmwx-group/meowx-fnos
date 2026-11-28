package mesh

import "testing"

func TestRelayViaName(t *testing.T) {
	home := &tsPeer{ID: "3", HostName: "home-openwrt", Addrs: []string{"203.0.113.9:41641", "192.168.1.1:41641"}}
	laptop := &tsPeer{ID: "4", HostName: "laptop", Addrs: []string{"203.0.113.9:52000"}}
	nas := &tsPeer{ID: "8", DNSName: "nas-v6.meowx.internal.", Addrs: []string{"[2001:db8::7]:41641"}}
	office := &tsPeer{ID: "10", HostName: "office", Addrs: []string{"198.51.100.20:41641"}}
	peers := []*tsPeer{home, laptop, nas, office}
	onlyHome := func(q *tsPeer) bool { return q == home }
	cases := []struct {
		name, relay string
		target      func(*tsPeer) bool
		want        string
	}{
		{"v4 + vni，唯一一台", "198.51.100.20:40000:vni:12345", nil, "office"},
		{"v4 不带 vni 字样", "198.51.100.20:40000:12345", nil, "office"},
		{"v6 带方括号", "[2001:db8::7]:40000:vni:9", nil, "nas-v6"},
		{"v6 不带 vni 字样", "[2001:db8::7]:40000:9", nil, "nas-v6"},
		{"同一公网 IP 两台、不知道谁是中继：不认", "203.0.113.9:40000:vni:1", nil, ""},
		{"同一公网 IP 两台、只有一台授权给本机", "203.0.113.9:40000:vni:1", onlyHome, "home-openwrt"},
		{"同一公网 IP 两台、都授权：不认", "203.0.113.9:40000:vni:1", func(*tsPeer) bool { return true }, ""},
		{"同一公网 IP 两台、端口碰巧对上一台也不认（不看端口）", "203.0.113.9:52000:vni:7", nil, ""},
		{"对不上", "192.0.2.1:40000:vni:1", nil, ""},
		{"写法不对", "garbage", nil, ""},
	}
	for _, c := range cases {
		target := &tsPeer{ID: "9", HostName: "po0", PeerRelay: c.relay}
		if got := relayViaName(target, append(peers, target), c.target); got != c.want {
			t.Errorf("%s：%q 应认成 %q，得到 %q", c.name, c.relay, c.want, got)
		}
	}
	self := &tsPeer{ID: "9", HostName: "po0", PeerRelay: "192.0.2.1:40000:vni:1", Addrs: []string{"192.0.2.1:41641"}}
	if got := relayViaName(self, []*tsPeer{self}, nil); got != "" {
		t.Errorf("对端自己不该认成中继：%q", got)
	}
	if v := peerView(&tsPeer{HostName: "x", Addrs: []string{"203.0.113.9:41641"}}); len(v.Addrs) != 1 {
		t.Errorf("网页的对端应带上端点：%+v", v)
	}
}
