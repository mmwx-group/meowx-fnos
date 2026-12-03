package store

import (
	"encoding/json"
	"os"
	"sync"

	"github.com/mmwx-group/meowx-fnos/agent/internal/localrules"
)

// LocalRulesSync：本地规则的同步状态（/data/local-rules-sync.json，规格 miaomiaowuC/Design/local-rules.md §3）：
// 上次同步到的是哪份订阅（主控主机|订阅键）、每条规则当时的去向。只存本机；文件没有或读不出 = 都没同步过。
type LocalRulesSync struct {
	mu   sync.Mutex
	path string
}

func OpenLocalRulesSync(path string) *LocalRulesSync { return &LocalRulesSync{path: path} }

func (l *LocalRulesSync) load() localrules.SyncState {
	var st localrules.SyncState
	if data, err := os.ReadFile(l.path); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func (l *LocalRulesSync) Get() localrules.SyncState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.load()
}

// Change 在锁里改一份、写盘
func (l *LocalRulesSync) Change(fn func(localrules.SyncState) localrules.SyncState) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	data, err := json.Marshal(fn(l.load()))
	if err != nil {
		return err
	}
	return WriteFileAtomic(l.path, data, 0o600)
}
