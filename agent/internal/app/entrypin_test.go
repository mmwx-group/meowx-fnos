package app

import (
	"reflect"
	"testing"
)

// 内核自动回退固定入口时那一行日志（component/entryoverride/pin.go 的 checkPinsLocked）→ 网页提示的素材
func TestParseEntryPinRelease(t *testing.T) {
	cases := []struct {
		line string
		want *EntryPinNotice
	}{
		// logrus 整行：正文带空格，加引号
		{`time="2026-12-04T10:00:00.000000000+08:00" level=warning msg="[Entry] chain 7：固定的入口 深圳入口 C（198.51.100.7） 不可用（主控判定异常），回到跟随主控（香港入口 A）"`,
			&EntryPinNotice{ChainID: 7, IP: "198.51.100.7", Name: "深圳入口 C", Cause: "unhealthy", Following: []string{"香港入口 A"}}},
		// 只有正文；没名字只有 IP；跟着多个入口
		{`[Entry] chain 12：固定的入口 198.51.100.9 不可用（已移出入口组），回到跟随主控（香港入口 A、203.0.113.12）`,
			&EntryPinNotice{ChainID: 12, IP: "198.51.100.9", Cause: "removed", Following: []string{"香港入口 A", "203.0.113.12"}}},
		// 链没了：内核写「回到 DNS」；IPv6；名字里带括号与引号
		{`time="x" level=warning msg="[Entry] chain 3：固定的入口 \"东京\"（备）（2001:db8::7） 不可用（链已删除），回到跟随主控（回到 DNS）"`,
			&EntryPinNotice{ChainID: 3, IP: "2001:db8::7", Name: `"东京"（备）`, Cause: "deleted", Following: []string{}}},
		// 不相干的行
		{`time="x" level=warning msg="[Entry] 香港 IEPL 链（chain 7）：固定入口 深圳入口 C（198.51.100.7），只在这台设备"`, nil},
		{`time="x" level=warning msg="[Entry] chain 7：恢复跟随主控（香港入口 A）"`, nil},
		{`time="x" level=info msg="[TCP] 1.2.3.4:5 --> example.com:443 match Match using 固定的入口"`, nil},
		{`[Entry] chain 7：固定的入口 不是地址 不可用（主控判定异常），回到跟随主控（A）`, nil},
		{`[Entry] chain 0：固定的入口 1.2.3.4 不可用（主控判定异常），回到跟随主控（A）`, nil},
	}
	for _, c := range cases {
		got, ok := ParseEntryPinRelease(c.line)
		if c.want == nil {
			if ok {
				t.Errorf("%q：不该认出来，得到 %+v", c.line, got)
			}
			continue
		}
		if !ok || !reflect.DeepEqual(got, *c.want) {
			t.Errorf("%q：\n得到 %+v（%v）\n想要 %+v", c.line, got, ok, *c.want)
		}
	}
}

// 内核输出经 OnLine 进来，最近一条带递增序号，从 EntryPinNotice 取（网页按序号判断是不是新的）
func TestEntryPinNoticeFromCoreOutput(t *testing.T) {
	a := &App{}
	if a.EntryPinNotice() != nil {
		t.Fatal("还没有回退时应为 nil")
	}
	a.observeCoreLine(`time="x" level=info msg="[Entry] chain 7：恢复跟随主控（香港入口 A）"`)
	if a.EntryPinNotice() != nil {
		t.Fatal("恢复跟随主控不是回退")
	}
	a.observeCoreLine(`time="x" level=warning msg="[Entry] chain 7：固定的入口 深圳入口 C（198.51.100.7） 不可用（主控判定异常），回到跟随主控（香港入口 A）"`)
	a.observeCoreLine(`time="x" level=warning msg="[Entry] chain 8：固定的入口 10.0.0.1 不可用（已移出入口组），回到跟随主控（回到 DNS）"`)
	n := a.EntryPinNotice()
	if n == nil || n.Seq != 2 || n.ChainID != 8 || n.IP != "10.0.0.1" || n.At == 0 || len(n.Following) != 0 {
		t.Fatalf("%+v", n)
	}
}
