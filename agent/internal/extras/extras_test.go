package extras

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sample = `{"success":true,"features":{"return_routes":true,"unlock_check":true},
 "nodes":{"香港 01":{"medal":"gold","routes":[{"carrier":"telecom","region":"北京","route_type":"CN2 GIA","gold":true}]}},
 "failed":["unlocks"]}`

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newCache() (*Cache, *clock) {
	k := &clock{t: time.Unix(1_800_000_000, 0)}
	return &Cache{Now: k.now}, k
}

func counting(out string, err error) (Runner, *atomic.Int32) {
	var n atomic.Int32
	return func(context.Context) (json.RawMessage, error) {
		n.Add(1)
		if err != nil {
			return nil, err
		}
		return json.RawMessage(out), nil
	}, &n
}

func TestNotLoggedIn(t *testing.T) {
	c, _ := newCache()
	run, n := counting(sample, nil)
	r := c.Get(context.Background(), false, "k", false, run)
	if r.LoggedIn || len(r.Nodes) != 0 || n.Load() != 0 {
		t.Fatalf("没登录应回空结果且不调内核：%+v calls=%d", r, n.Load())
	}
	if r.Nodes == nil || r.Features == nil {
		t.Fatal("nodes / features 应是空对象而不是 null")
	}
}

func TestCachesTenMinutes(t *testing.T) {
	c, k := newCache()
	run, n := counting(sample, nil)
	r := c.Get(context.Background(), true, "k", false, run)
	if !r.LoggedIn || r.Error != "" || len(r.Nodes) != 1 || !r.Features["return_routes"] || len(r.Failed) != 1 {
		t.Fatalf("结果不对：%+v", r)
	}
	if r.FetchedAt != k.t.Unix() {
		t.Fatalf("fetched_at = %d", r.FetchedAt)
	}
	k.t = k.t.Add(9 * time.Minute)
	c.Get(context.Background(), true, "k", false, run)
	if n.Load() != 1 {
		t.Fatalf("10 分钟内不应重拉，调了 %d 次", n.Load())
	}
	k.t = k.t.Add(2 * time.Minute)
	c.Get(context.Background(), true, "k", false, run)
	if n.Load() != 2 {
		t.Fatalf("过期后应重拉，调了 %d 次", n.Load())
	}
	c.Get(context.Background(), true, "k", true, run)
	if n.Load() != 3 {
		t.Fatalf("force 应重拉，调了 %d 次", n.Load())
	}
}

func TestKeyChangeInvalidates(t *testing.T) {
	c, _ := newCache()
	run, n := counting(sample, nil)
	c.Get(context.Background(), true, "a", false, run)
	c.Get(context.Background(), true, "b", false, run)
	if n.Load() != 2 {
		t.Fatalf("运行配置变了应重拉，调了 %d 次", n.Load())
	}
	// 退出登录再登录：缓存清掉
	c.Get(context.Background(), false, "", false, run)
	c.Get(context.Background(), true, "b", false, run)
	if n.Load() != 3 {
		t.Fatalf("重新登录后应重拉，调了 %d 次", n.Load())
	}
}

func TestFailureKeepsLastResult(t *testing.T) {
	c, k := newCache()
	ok, _ := counting(sample, nil)
	c.Get(context.Background(), true, "k", false, ok)
	firstAt := k.t.Unix()

	k.t = k.t.Add(11 * time.Minute)
	bad, nBad := counting("", errors.New("主控连不上"))
	r := c.Get(context.Background(), true, "k", false, bad)
	if r.Error != "主控连不上" || len(r.Nodes) != 1 || r.FetchedAt != firstAt {
		t.Fatalf("失败时应保留上次结果并带错误：%+v", r)
	}
	// 失败后 1 分钟内不重试
	k.t = k.t.Add(30 * time.Second)
	r = c.Get(context.Background(), true, "k", false, bad)
	if nBad.Load() != 1 || r.Error == "" {
		t.Fatalf("失败后 1 分钟内不应重试：calls=%d %+v", nBad.Load(), r)
	}
	k.t = k.t.Add(31 * time.Second)
	c.Get(context.Background(), true, "k", false, bad)
	if nBad.Load() != 2 {
		t.Fatalf("过了 1 分钟应重试，调了 %d 次", nBad.Load())
	}
	// 成功一次后错误清掉
	r = c.Get(context.Background(), true, "k", true, ok)
	if r.Error != "" || len(r.Nodes) != 1 {
		t.Fatalf("成功后应清掉错误：%+v", r)
	}
}

func TestFailureWithoutPrevious(t *testing.T) {
	c, _ := newCache()
	bad, _ := counting("", errors.New("会话已失效"))
	r := c.Get(context.Background(), true, "k", false, bad)
	if !r.LoggedIn || r.Error != "会话已失效" || len(r.Nodes) != 0 || r.FetchedAt != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestBadJSON(t *testing.T) {
	c, _ := newCache()
	run, _ := counting("not json", nil)
	if r := c.Get(context.Background(), true, "k", false, run); r.Error == "" {
		t.Fatal("内核输出不是 JSON 应算失败")
	}
}

func TestConcurrentRequestsShareOneRun(t *testing.T) {
	c, _ := newCache()
	release := make(chan struct{})
	var n atomic.Int32
	run := func(context.Context) (json.RawMessage, error) {
		n.Add(1)
		<-release
		return json.RawMessage(sample), nil
	}
	var wg sync.WaitGroup
	results := make([]Result, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = c.Get(context.Background(), true, "k", i%2 == 0, run)
		}(i)
	}
	// 等所有请求都进来（第一个在跑，其余在等）
	deadline := time.Now().Add(2 * time.Second)
	for n.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n.Load() != 1 {
		t.Fatalf("并发请求应只跑一次，跑了 %d 次", n.Load())
	}
	for i, r := range results {
		if len(r.Nodes) != 1 {
			t.Fatalf("第 %d 个请求没拿到结果：%+v", i, r)
		}
	}
}

func TestWaiterCancelReturnsSnapshot(t *testing.T) {
	c, _ := newCache()
	release := make(chan struct{})
	run := func(context.Context) (json.RawMessage, error) {
		<-release
		return json.RawMessage(sample), nil
	}
	go c.Get(context.Background(), true, "k", false, run)
	for {
		c.mu.Lock()
		busy := c.inflight != nil
		c.mu.Unlock()
		if busy {
			break
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := c.Get(ctx, true, "k", false, run)
	if len(r.Nodes) != 0 {
		t.Fatalf("请求断开时应直接回当前快照：%+v", r)
	}
	close(release)
}
