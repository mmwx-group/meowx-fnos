package mesh

import (
	"testing"
	"time"
)

func TestRelayScript(t *testing.T) {
	want := `*filter
:MEOWX_MESH_RELAY - [0:0]
-A MEOWX_MESH_RELAY -p udp --dport 40000 -j ACCEPT
-I INPUT 1 -j MEOWX_MESH_RELAY
COMMIT
`
	if got := relayScript(40000).String(); got != want {
		t.Fatalf("得到：\n%s", got)
	}
}

// tailscaled 崩溃后的退避：1、2、4…封顶 60 秒；跑满 2 分钟才退出的从 1 秒重来
func TestNextBackoff(t *testing.T) {
	d := time.Duration(0)
	var got []int
	for i := 0; i < 8; i++ {
		d = nextBackoff(d, time.Second)
		got = append(got, int(d/time.Second))
	}
	if want := []int{1, 2, 4, 8, 16, 32, 60, 60}; len(got) != len(want) || got[6] != 60 || got[0] != 1 || got[3] != 8 {
		t.Fatalf("%v", got)
	}
	if nextBackoff(time.Minute, 3*time.Minute) != time.Second {
		t.Fatal("跑够久了要从 1 秒重来")
	}
}

// 走设备中继的对端：网页拿到 peer_relay（先于直连判断）
func TestPeerViewRelay(t *testing.T) {
	v := peerView(&tsPeer{HostName: "po0", Online: true, Relay: "meowx-7", PeerRelay: "203.0.113.7:40000:vni:12", RxBytes: 5, TxBytes: 7})
	if v.PeerRelay != "203.0.113.7:40000:vni:12" || v.Direct || v.RxBytes != 5 || v.TxBytes != 7 {
		t.Fatalf("%+v", v)
	}
}
