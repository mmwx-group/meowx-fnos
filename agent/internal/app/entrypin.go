package app

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// 管理员自选转发链入口（规格 miaomiaowuC/Design/entry-pick.md §2 自动回退 / §3 回退提醒）：
// 本机固定的入口被主控判定异常、移出入口组或链被删掉时，内核清掉固定，并调 PUT /meowx/realtime 配的 hook
// （与订阅变更同一个地址，正文 kind = entry_pin_released，见 api.subscriptionChanged）。
// 这里记成最近一条回退、写一行日志，经 GET /api/status 的 entry_pin 交给网页弹提示（网页只提示打开之后才发生的）。

// EntryPinNotice 一次自动回退（字段同内核 hook 的正文，另加控制服务给的序号）
type EntryPinNotice struct {
	Seq       int64    `json:"seq"`
	Panel     string   `json:"panel"` // 主控地址（规范化后的 base，与 /meowx/entries 记录的 source 同一种写法）
	ChainID   int64    `json:"chainId"`
	IP        string   `json:"ip"`
	Name      string   `json:"name,omitempty"`
	Group     string   `json:"group,omitempty"`
	Reason    string   `json:"reason"`    // unhealthy 主控判定异常 / removed 已移出入口组 / deleted 链已删除
	Following []string `json:"following"` // 回退之后跟着的入口（名字或 IP）；空 = 主控没有发布入口（回到 DNS）
	IPs       []string `json:"ips"`       // following 对应的 IP
	At        int64    `json:"at"`        // 内核清掉固定的时间（毫秒）
}

type entryPinState struct {
	mu   sync.Mutex
	seq  int64
	last *EntryPinNotice
}

var pinReasons = map[string]string{"unhealthy": "主控判定异常", "removed": "已移出入口组", "deleted": "链已删除"}

// OnEntryPinReleased 内核 hook 交来的一次自动回退：记成最近一条、写一行日志
func (a *App) OnEntryPinReleased(n EntryPinNotice) {
	if n.Following == nil {
		n.Following = []string{}
	}
	if n.IPs == nil {
		n.IPs = []string{}
	}
	if n.At <= 0 {
		n.At = time.Now().UnixMilli()
	}
	a.pins.mu.Lock()
	a.pins.seq++
	n.Seq = a.pins.seq
	a.pins.last = &n
	a.pins.mu.Unlock()

	label := n.IP
	if n.Name != "" {
		label = n.Name + "（" + n.IP + "）"
	}
	reason := pinReasons[n.Reason]
	if reason == "" {
		reason = n.Reason
	}
	following := "回到 DNS"
	if len(n.Following) > 0 {
		following = strings.Join(n.Following, "、")
	}
	a.Log.Add("agent", fmt.Sprintf("[Entry] chain %d：固定的入口 %s 不可用（%s），回到跟随主控（%s）", n.ChainID, label, reason, following))
}

// EntryPinNotice 最近一次自动回退（控制服务这次启动以来）；没有回 nil
func (a *App) EntryPinNotice() *EntryPinNotice {
	a.pins.mu.Lock()
	defer a.pins.mu.Unlock()
	if a.pins.last == nil {
		return nil
	}
	n := *a.pins.last
	n.Following = append([]string{}, n.Following...)
	n.IPs = append([]string{}, n.IPs...)
	return &n
}
