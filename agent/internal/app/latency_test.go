package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const latencyProxiesJSON = `{"proxies":{
  "GLOBAL":{"type":"Selector","all":["香港","只在全局"],"now":"香港"},
  "节点选择":{"type":"Selector","all":["自动","香港","DIRECT","REJECT"],"now":"自动","testUrl":"https://a.example/204"},
  "自动":{"type":"URLTest","all":["香港","日本 1/2"],"now":"日本 1/2","testUrl":"https://b.example/204"},
  "内部":{"type":"Selector","all":["只在隐藏组"],"now":"只在隐藏组","hidden":true},
  "香港":{"type":"Vless"},"日本 1/2":{"type":"Trojan"},"只在全局":{"type":"Vless"},"只在隐藏组":{"type":"Vless"},
  "DIRECT":{"type":"Direct"},"REJECT":{"type":"Reject"}}}`

// 假外部控制：/proxies 回上面那份，其余请求记下来（onDelay 在应答前调）
func latencyApp(t *testing.T, onDelay func(a *App)) (*App, func() []string) {
	t.Helper()
	a, _ := newLocalRulesApp(t)
	old := latencyStartDelay
	latencyStartDelay = 0
	t.Cleanup(func() { latencyStartDelay = old })
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
		case "/proxies":
			fmt.Fprint(w, latencyProxiesJSON)
		default:
			mu.Lock()
			calls = append(calls, r.URL.Path+" "+r.URL.Query().Get("url")+" "+r.URL.Query().Get("timeout"))
			mu.Unlock()
			if onDelay != nil {
				onDelay(a)
			}
		}
	}))
	t.Cleanup(srv.Close)
	a.Core.API = strings.TrimPrefix(srv.URL, "http://")
	if err := a.Core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Core.Stop)
	return a, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
}

func TestLatencyAfterStart(t *testing.T) {
	a, calls := latencyApp(t, nil)
	a.testLatencyAfterStart(context.Background(), a.Core.Status().StartedAt)
	got := map[string]int{}
	for _, c := range calls() {
		got[c]++
	}
	// 全是逐个节点测（整组接口会取消自动组里固定的节点）；每个组用自己的地址；嵌套组取它选到的节点
	want := map[string]int{
		"/proxies/日本 1/2/delay https://a.example/204 5000": 1,
		"/proxies/香港/delay https://a.example/204 5000":     1,
		"/proxies/DIRECT/delay https://a.example/204 5000": 1,
		"/proxies/香港/delay https://b.example/204 5000":     1,
		"/proxies/日本 1/2/delay https://b.example/204 5000": 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}

	// 不是这次起的内核：一个都不测
	before := len(calls())
	a.testLatencyAfterStart(context.Background(), a.Core.Status().StartedAt-1)
	if len(calls()) != before {
		t.Fatal("内核已经换了一个，不该再测")
	}
}

func TestLatencyTargetsCustomURL(t *testing.T) {
	proxies := map[string]latencyProxy{
		"A": {Type: "Selector", All: []string{"n"}, TestURL: "https://a.example"},
		"B": {Type: "Selector", All: []string{"n", "没有这个节点"}},
		"n": {Type: "Vless"},
	}
	if got := latencyTargets(proxies, " https://my.example "); !reflect.DeepEqual(got, []latencyTarget{{"n", "https://my.example"}}) {
		t.Fatalf("设置了测速地址就一律用它、同一节点只测一次：%v", got)
	}
	if got := latencyTargets(proxies, ""); !reflect.DeepEqual(got, []latencyTarget{{"n", "https://a.example"}, {"n", latencyDefaultURL}}) {
		t.Fatalf("没设置时按组取、组没写用内置默认：%v", got)
	}
}
