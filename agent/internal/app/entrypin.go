package app

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 管理员自选转发链入口（规格 miaomiaowuC/Design/entry-pick.md §2 自动回退 / §3 回退提醒）：
// 本机固定的入口被主控判定异常、移出入口组或链被删掉时，内核清掉固定并记一行 warning 日志
// （「[Entry] chain 7：固定的入口 深圳入口 C（198.51.100.7） 不可用（主控判定异常），回到跟随主控（香港入口 A）」）。
// 内核的通知回调（entry_pin_released）只接到 meowC 的桥接上，以独立程序跑时交不出来：这里从内核输出里认这一行，
// 记成最近一条回退，经 GET /api/status 的 entry_pin 交给网页弹提示（网页只提示打开之后才发生的）。
// 日志页里本来就有这一行（内核来源），不另记。内核日志级别设成 error / silent 时这一行不输出，也就不提示。

// EntryPinNotice 一次自动回退
type EntryPinNotice struct {
	Seq       int64    `json:"seq"`
	ChainID   int64    `json:"chainId"`
	IP        string   `json:"ip"`
	Name      string   `json:"name,omitempty"`
	Cause     string   `json:"cause"`     // unhealthy 主控判定异常 / removed 已移出入口组 / deleted 链已删除
	Following []string `json:"following"` // 回退之后跟着的入口（名字或 IP）；空 = 主控没有发布入口（回到 DNS）
	At        int64    `json:"at"`        // 控制服务看到这一行的时间（毫秒）
}

type entryPinState struct {
	mu   sync.Mutex
	seq  int64
	last *EntryPinNotice
}

var (
	// logrus 文本格式里的正文：msg="…"（带空格时加引号、按 Go 字符串转义）或 msg=不带空格的一段
	coreMsgRe = regexp.MustCompile(`\bmsg=("(?:[^"\\]|\\.)*"|\S+)`)
	pinLineRe = regexp.MustCompile(`^\[Entry\] chain (\d+)：固定的入口 (.+) 不可用（(主控判定异常|已移出入口组|链已删除)），回到跟随主控（(.*)）$`)
)

var pinCauses = map[string]string{"主控判定异常": "unhealthy", "已移出入口组": "removed", "链已删除": "deleted"}

// ParseEntryPinRelease 认内核输出的一行是不是固定入口的自动回退。line 可以是 logrus 的整行，也可以只是正文
func ParseEntryPinRelease(line string) (EntryPinNotice, bool) {
	msg := strings.TrimSpace(line)
	if !strings.Contains(msg, "固定的入口") {
		return EntryPinNotice{}, false
	}
	if m := coreMsgRe.FindStringSubmatch(msg); m != nil {
		msg = m[1]
		if strings.HasPrefix(msg, `"`) {
			u, err := strconv.Unquote(msg)
			if err != nil {
				return EntryPinNotice{}, false
			}
			msg = u
		}
	}
	m := pinLineRe.FindStringSubmatch(strings.TrimSpace(msg))
	if m == nil {
		return EntryPinNotice{}, false
	}
	chain, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || chain == 0 {
		return EntryPinNotice{}, false
	}
	name, ip, ok := splitIPLabel(m[2])
	if !ok {
		return EntryPinNotice{}, false
	}
	n := EntryPinNotice{ChainID: chain, IP: ip, Name: name, Cause: pinCauses[m[3]], Following: []string{}}
	// 内核写「回到 DNS」= 主控现在没有发布入口
	if f := strings.TrimSpace(m[4]); f != "" && f != "回到 DNS" {
		for _, part := range strings.Split(f, "、") {
			if part = strings.TrimSpace(part); part != "" {
				n.Following = append(n.Following, part)
			}
		}
	}
	return n, true
}

// splitIPLabel 「名称（IP）」或单独的 IP → 名称、IP
func splitIPLabel(label string) (name, ip string, ok bool) {
	label = strings.TrimSpace(label)
	if a, err := netip.ParseAddr(label); err == nil {
		return "", a.String(), true
	}
	i := strings.LastIndex(label, "（")
	if i <= 0 || !strings.HasSuffix(label, "）") {
		return "", "", false
	}
	a, err := netip.ParseAddr(strings.TrimSuffix(label[i+len("（"):], "）"))
	if err != nil {
		return "", "", false
	}
	return strings.TrimSpace(label[:i]), a.String(), true
}

// observeCoreLine 内核的每一行输出（core.Supervisor.OnLine）
func (a *App) observeCoreLine(line string) {
	n, ok := ParseEntryPinRelease(line)
	if !ok {
		return
	}
	a.pins.mu.Lock()
	defer a.pins.mu.Unlock()
	a.pins.seq++
	n.Seq = a.pins.seq
	n.At = time.Now().UnixMilli()
	a.pins.last = &n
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
	return &n
}
