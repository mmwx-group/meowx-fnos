// Package extras：节点页的三网回程奖牌与解锁检测结论（`meowx-core panel extras <运行配置>` 的结果）。
// 主控按需拉：结果在内存里缓存 10 分钟，运行配置或登录状态变了就作废；同一时间只跑一次，并发请求等同一次的结果；
// 失败时保留上一次的结果并带上错误，失败后 1 分钟内不再重试（强制刷新除外）。
package extras

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

const (
	TTL        = 10 * time.Minute
	RetryAfter = time.Minute
)

// Runner 跑一次 `panel extras`，返回内核输出的那一行 JSON
type Runner func(ctx context.Context) (json.RawMessage, error)

// Result：GET /api/node-extras 的回包
type Result struct {
	LoggedIn  bool                       `json:"logged_in"`
	Features  map[string]bool            `json:"features"`
	Nodes     map[string]json.RawMessage `json:"nodes"`
	Failed    []string                   `json:"failed,omitempty"` // 主控那边没拿到的部分（return_routes / unlocks）
	FetchedAt int64                      `json:"fetched_at,omitempty"`
	Error     string                     `json:"error,omitempty"` // 最近一次拉取失败的原因（nodes 是上一次成功的结果）
}

// 内核输出里要的字段
type coreOut struct {
	Features map[string]bool            `json:"features"`
	Nodes    map[string]json.RawMessage `json:"nodes"`
	Failed   []string                   `json:"failed"`
}

type call struct {
	key  string
	done chan struct{}
}

type Cache struct {
	Now func() time.Time // 测试用；nil = time.Now

	mu       sync.Mutex
	key      string // 运行配置 + 登录状态的指纹：变了就作废
	ok       *Result
	okAt     time.Time
	err      string
	errAt    time.Time
	inflight *call
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func empty(loggedIn bool) Result {
	return Result{LoggedIn: loggedIn, Features: map[string]bool{}, Nodes: map[string]json.RawMessage{}}
}

// Get：没登录主控回空结果（并清掉缓存）；否则缓存有效就直接给，过期 / 指纹变了 / force 时跑一次 run。
// run 用独立的 context（不跟请求走：一个请求断开不打断别人在等的那次）
func (c *Cache) Get(ctx context.Context, loggedIn bool, key string, force bool, run Runner) Result {
	c.mu.Lock()
	if !loggedIn {
		c.key, c.ok, c.err = "", nil, ""
		c.mu.Unlock()
		return empty(false)
	}
	if key != c.key {
		c.key, c.ok, c.err = key, nil, ""
		c.okAt, c.errAt = time.Time{}, time.Time{}
	}
	for c.inflight != nil {
		// 有一次正在跑：等它（force 也不再另跑一次，等到的就是新结果）；它跑的是旧配置的就等完再按新配置跑
		f := c.inflight
		c.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			c.mu.Lock()
			r := c.snapshotLocked()
			c.mu.Unlock()
			return r
		}
		c.mu.Lock()
		if f.key == c.key {
			r := c.snapshotLocked()
			c.mu.Unlock()
			return r
		}
	}
	now := c.now()
	fresh := c.ok != nil && now.Sub(c.okAt) < TTL && c.errAt.Before(c.okAt)
	backoff := c.err != "" && now.Sub(c.errAt) < RetryAfter
	if !force && (fresh || backoff) {
		r := c.snapshotLocked()
		c.mu.Unlock()
		return r
	}
	f := &call{key: c.key, done: make(chan struct{})}
	c.inflight = f
	startKey := f.key
	c.mu.Unlock()

	out, err := run(context.Background())
	var parsed coreOut
	if err == nil {
		err = json.Unmarshal(out, &parsed)
	}

	c.mu.Lock()
	c.inflight = nil
	close(f.done)
	if c.key == startKey { // 跑的过程中配置 / 登录变了：结果作废，不写回
		if err != nil {
			c.err, c.errAt = err.Error(), c.now()
		} else {
			r := empty(true)
			if parsed.Features != nil {
				r.Features = parsed.Features
			}
			if parsed.Nodes != nil {
				r.Nodes = parsed.Nodes
			}
			r.Failed = parsed.Failed
			c.ok, c.okAt, c.err = &r, c.now(), ""
			r.FetchedAt = c.okAt.Unix()
		}
	}
	r := c.snapshotLocked()
	c.mu.Unlock()
	return r
}

func (c *Cache) snapshotLocked() Result {
	r := empty(true)
	if c.ok != nil {
		r = *c.ok
		r.FetchedAt = c.okAt.Unix()
	}
	r.Error = c.err
	return r
}
