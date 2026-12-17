package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// 内核起来后给全部节点测一次延迟（同客户端的「启动自动测速」）：结果由内核记进各节点的延迟历史，节点页打开就有数字。
// 内核重启后历史是空的，所以每次起内核都测一次；热重载不算。
// 逐个节点调 /proxies/{节点}/delay，不用 /group/{组}/delay——那个接口会把自动组里用户固定的节点取消掉，自动测速不能动用户的选择

const (
	latencyDefaultURL  = "https://www.gstatic.com/generate_204" // 同网页 testurl.js 的 DEFAULT_TEST_URL
	latencyTimeoutMS   = 5000                                   // 同节点页手动测速
	latencyConcurrency = 10                                     // 同内核健康检查的并发
)

// 刚起来先让出几秒给透明代理下发与第一批连接
var latencyStartDelay = 3 * time.Second

type latencyProxy struct {
	Type    string   `json:"type"`
	All     []string `json:"all"`
	Now     string   `json:"now"`
	TestURL string   `json:"testUrl"`
	Hidden  bool     `json:"hidden"`
}

type latencyTarget struct{ Name, URL string }

// latencyTargets：节点页看得到的组里的全部节点，地址按节点页的规则取（设置里的 > 组写的 > 内置默认），同一节点同一地址只测一次。
// 成员是组的取它当前一路选到的节点（节点页显示的就是那个节点的延迟）；REJECT 这类没有延迟可测
func latencyTargets(proxies map[string]latencyProxy, setting string) []latencyTarget {
	names := make([]string, 0, len(proxies))
	for name, p := range proxies {
		if p.All != nil && !p.Hidden && name != "GLOBAL" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	seen := map[latencyTarget]bool{}
	var out []latencyTarget
	for _, group := range names {
		testURL := latencyDefaultURL
		if s := strings.TrimSpace(setting); s != "" {
			testURL = s
		} else if s := strings.TrimSpace(proxies[group].TestURL); s != "" {
			testURL = s
		}
		for _, name := range proxies[group].All {
			for i := 0; i < 8 && proxies[name].Now != ""; i++ {
				name = proxies[name].Now
			}
			p, ok := proxies[name]
			t := latencyTarget{name, testURL}
			if !ok || p.All != nil || seen[t] {
				continue
			}
			switch p.Type {
			case "Reject", "RejectDrop", "Pass", "Dns", "Compatible":
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

// testLatencyAfterStart：startedAt 是这次起的内核；中途它停了 / 换了一个，剩下的就不测了（新起的那个自己会测）
func (a *App) testLatencyAfterStart(ctx context.Context, startedAt int64) {
	time.Sleep(latencyStartDelay)
	current := func() bool {
		st := a.Core.Status()
		return st.Running && st.StartedAt == startedAt
	}
	if !current() {
		return
	}
	proxies, err := a.coreProxies(ctx)
	if err != nil {
		a.Log.Add("agent", "启动后测延迟：读节点列表失败："+err.Error())
		return
	}
	targets := latencyTargets(proxies, a.Settings.Get().TestURL)
	if len(targets) == 0 {
		return
	}
	sem := make(chan struct{}, latencyConcurrency)
	var wg sync.WaitGroup
	for _, t := range targets {
		sem <- struct{}{}
		if !current() {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			_, _ = a.Core.Call(ctx, http.MethodGet, fmt.Sprintf("/proxies/%s/delay?url=%s&timeout=%d",
				url.PathEscape(t.Name), url.QueryEscape(t.URL), latencyTimeoutMS), nil)
		}()
	}
	wg.Wait()
	if current() {
		a.Log.Add("agent", fmt.Sprintf("启动后测延迟：测完 %d 个节点", len(targets)))
	}
}

func (a *App) coreProxies(ctx context.Context) (map[string]latencyProxy, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+a.Core.API+"/proxies", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.Core.Secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Proxies map[string]latencyProxy `json:"proxies"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out.Proxies, err
}
