package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 假内核：每次被拉起来把自己的 PID 记进 <工作目录>/pids；工作目录里有 crash 文件就删掉它并立刻退出（装作崩了），否则一直睡着。
const fakeCoreScript = `#!/bin/sh
home="$2"
echo $$ >> "$home/pids"
if [ -e "$home/crash" ]; then
	rm -f "$home/crash"
	exit 1
fi
exec sleep 60
`

func newFakeSupervisor(t *testing.T) (*Supervisor, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-core")
	if err := os.WriteFile(bin, []byte(fakeCoreScript), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	// 外部控制一直答得上：Start 的「等它能用」立刻过
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(api.Close)
	s := &Supervisor{
		Paths: Paths{Binary: bin, HomeDir: home, Panel: dir},
		API:   strings.TrimPrefix(api.URL, "http://"), Log: NewRing(64),
	}
	t.Cleanup(func() {
		s.Stop()
		for _, pid := range fakePIDs(t, home) { // 没被监管管住的（修之前会有）也收掉
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return s, home
}

func fakePIDs(t *testing.T, home string) []int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "pids"))
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Fields(string(data)) {
		if pid, err := strconv.Atoi(line); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func alive(pids []int) (n int) {
	for _, pid := range pids {
		if syscall.Kill(pid, 0) == nil {
			n++
		}
	}
	return n
}

// waitPIDs 等假内核被拉起 n 次（进程起来到它把 PID 记下之间有一小段）
func waitPIDs(t *testing.T, home string, n int) []int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		pids := fakePIDs(t, home)
		if len(pids) >= n || time.Now().After(deadline) {
			return pids
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// crashOnce 起一次、让它立刻崩掉，等监管进入退避（第一次退避 2 秒）
func crashOnce(t *testing.T, s *Supervisor, home string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "crash"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if st := s.Status(); !st.Running && st.Restarts == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("内核没有按预期崩掉: %+v", s.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 内核崩了、监管在退避等重启的这段时间里又被要求启动一次（保存设置 = 重新套用）：
// 以前退避到点还会再起一个，两个内核抢同一组端口，后起的那个不归监管管、停不掉。
func TestStartDuringBackoffSpawnsOnce(t *testing.T) {
	t.Parallel()
	s, home := newFakeSupervisor(t)
	crashOnce(t, s, home)
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("退避期间的 Start: %v", err)
	}
	waitPIDs(t, home, 2)
	time.Sleep(2600 * time.Millisecond) // 过了第一次退避的 2 秒
	pids := fakePIDs(t, home)
	if len(pids) != 2 || alive(pids) != 1 {
		t.Fatalf("应当只多起一个内核（共拉起 2 次、活着 1 个），实际拉起 %d 次、活着 %d 个", len(pids), alive(pids))
	}
	if st := s.Status(); !st.Running || st.Restarts != 0 {
		t.Fatalf("监管应当管着新起的那个: %+v", st)
	}
	s.Stop()
	if alive(pids) != 0 {
		t.Fatal("Stop 之后不该还有内核活着")
	}
}

// 退避期间停掉：到点不再重启；之后再启动只起一个。
func TestStopDuringBackoffDoesNotRespawn(t *testing.T) {
	t.Parallel()
	s, home := newFakeSupervisor(t)
	crashOnce(t, s, home)
	s.Stop()
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitPIDs(t, home, 2)
	s.Stop()
	time.Sleep(2600 * time.Millisecond)
	pids := fakePIDs(t, home)
	if len(pids) != 2 || alive(pids) != 0 {
		t.Fatalf("停掉之后退避到点不该再起内核（共拉起 2 次、活着 0 个），实际拉起 %d 次、活着 %d 个", len(pids), alive(pids))
	}
	if s.Status().Running {
		t.Fatal("停掉之后不该在跑")
	}
}

// 没人插手时崩了照常按退避重启一次（别把正常的重启修没了）。
func TestCrashRestartsAfterBackoff(t *testing.T) {
	t.Parallel()
	s, home := newFakeSupervisor(t)
	crashOnce(t, s, home)
	deadline := time.Now().Add(4 * time.Second)
	for !s.Status().Running {
		if time.Now().After(deadline) {
			t.Fatal("退避到点应当重启")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pids := waitPIDs(t, home, 2); len(pids) != 2 || alive(pids) != 1 {
		t.Fatalf("应当重启一次: 拉起 %d 次、活着 %d 个", len(pids), alive(pids))
	}
}
