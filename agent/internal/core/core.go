// Package core：看管 meowx-core 进程（起停、崩了重启、日志）、调它的 panel 子命令、试读配置。
package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mmwx-group/meowx-fnos/agent/internal/platform"
)

// Paths：内核相关的文件位置（都在 /data 下，挂出来的数据卷）
type Paths struct {
	Binary  string // /usr/bin/meowx-core
	HomeDir string // 内核工作目录：运行配置、geo 数据、缓存、规则集
	Panel   string // panel 子命令的状态目录
}

func (p Paths) ConfigPath() string { return filepath.Join(p.HomeDir, "config.yaml") }

// AkileResultPath：AkileCDN 白名单每个节点上一次的结果（OpenWrt 版放内存盘 /var/run/meowx/akile.json）。
// 控制服务启动时删掉，等同内存盘：重启后显示「还没更新过」、第一轮一定写
func (p Paths) MkcloudResultPath() string { return filepath.Join(p.Panel, "mkcloud-results.json") }
func (p Paths) MkcloudStatePath() string  { return filepath.Join(p.Panel, "mkcloud.json") }

func (p Paths) AkileResultPath() string { return filepath.Join(p.Panel, "akile-results.json") }

// AkileStatePath：AkileCDN 白名单的设置（开关、API Key、节点列表；OpenWrt 版存 uci）
func (p Paths) AkileStatePath() string { return filepath.Join(p.Panel, "akile.json") }

// PanelEnv：panel 子命令的状态文件指到数据卷（OpenWrt 版在 /etc/meowx）
func (p Paths) PanelEnv() []string {
	return []string{
		"MEOWX_PANEL_STATE=" + filepath.Join(p.Panel, "panel.json"),
		"MEOWX_PO0_STATE=" + filepath.Join(p.Panel, "po0.json"),
		"MEOWX_GGY_RESULTS=" + filepath.Join(p.Panel, "ggy-results.json"),
		"MEOWX_PO0_RESULTS=" + filepath.Join(p.Panel, "po0-results.json"), // po0 每台上一次上报的结果（老内核不认，忽略）
		"MEOWX_APP_LOG=" + filepath.Join(p.Panel, "app.log"),
		"MEOWX_GGY_STATE=" + filepath.Join(p.Panel, "ggy.json"), // 没有 uci，GGY 设置存文件
		"MEOWX_AKILE_STATE=" + p.AkileStatePath(),               // AkileCDN 白名单同样存文件
		"MEOWX_AKILE_RESULT=" + p.AkileResultPath(),
		"MEOWX_MKCLOUD_RESULT=" + p.MkcloudResultPath(),
		"MEOWX_MESH_OS=" + platform.Current().MeshOS, // 喵窝入网时报给主控的系统 / 客户端（飞牛版 fnos / meowx-fnos）
		"MEOWX_MESH_CLIENT=" + platform.Current().MeshClient,
	}
}

// Supervisor：一个内核进程
type Supervisor struct {
	Paths  Paths
	API    string // 外部控制地址（127.0.0.1:端口）
	Secret string
	Log    *Ring

	mu        sync.Mutex
	cmd       *exec.Cmd
	want      bool // 用户要它在跑（崩了就重启）
	startedAt time.Time
	lastErr   string
	done      chan struct{}
	restarts  int
	// epoch 每次 Start / Stop 加一。内核崩了之后的重启要先退避一段，这期间用户又启动 / 停止过的话，
	// 退避到点的那次重启就过时了（epoch 对不上），作罢——以前它只看 want，退避期间 Start 过一次就会再起第二个内核
	epoch int
}

type Status struct {
	Running   bool   `json:"running"`
	StartedAt int64  `json:"started_at,omitempty"`
	Error     string `json:"error,omitempty"`
	Restarts  int    `json:"restarts"`
}

func (s *Supervisor) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Running: s.cmd != nil, Error: s.lastErr, Restarts: s.restarts}
	if s.cmd != nil {
		st.StartedAt = s.startedAt.Unix()
	}
	return st
}

// Start 起内核并等它的外部控制能用（最多 30 秒）。已经在跑就先停。
func (s *Supervisor) Start(ctx context.Context) error {
	s.Stop()
	s.mu.Lock()
	s.want = true
	s.restarts = 0
	s.epoch++
	epoch := s.epoch
	s.mu.Unlock()
	if err := s.spawn(epoch); err != nil {
		return err
	}
	return s.waitReady(ctx, 30*time.Second)
}

// spawn 起一个内核进程。epoch 是发起这次启动时的代数：已经不是当前这一代（期间又 Start / Stop 过）、
// 用户不要它跑了、或者已经有一个在跑，都不起。
func (s *Supervisor) spawn(epoch int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.want || s.epoch != epoch || s.cmd != nil {
		return nil
	}
	cmd := exec.Command(s.Paths.Binary, "-d", s.Paths.HomeDir, "-f", s.Paths.ConfigPath())
	cmd.Env = append(os.Environ(), s.Paths.PanelEnv()...)
	cmd.Env = append(cmd.Env, "SAFE_PATHS="+s.Paths.HomeDir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		s.lastErr = err.Error()
		return err
	}
	s.cmd, s.startedAt, s.lastErr = cmd, time.Now(), ""
	done := make(chan struct{})
	s.done = done
	go s.pump(out)
	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		if s.cmd == cmd {
			s.cmd = nil
		}
		want := s.want
		if want {
			msg := "内核退出"
			if err != nil {
				msg += "：" + err.Error()
			}
			s.lastErr = msg
			s.restarts++
		}
		restarts := s.restarts
		epoch := s.epoch
		s.mu.Unlock()
		close(done)
		if want {
			s.Log.Add("agent", fmt.Sprintf("内核意外退出（第 %d 次），稍后重启", restarts))
			// 退避：2s、4s … 封顶 60s
			delay := time.Duration(1<<min(restarts, 5)) * time.Second
			if delay > time.Minute {
				delay = time.Minute
			}
			time.Sleep(delay)
			_ = s.spawn(epoch)
		}
	}()
	return nil
}

func (s *Supervisor) pump(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		s.Log.Add("core", sc.Text())
	}
}

// Stop 停内核（先 SIGTERM，5 秒不退再 SIGKILL）
func (s *Supervisor) Stop() {
	s.mu.Lock()
	s.want = false
	s.epoch++
	cmd, done := s.cmd, s.done
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

func (s *Supervisor) waitReady(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := s.Ping(ctx); err == nil {
			return nil
		}
		s.mu.Lock()
		running := s.cmd != nil
		lastErr := s.lastErr
		s.mu.Unlock()
		if !running && lastErr != "" {
			return errors.New(lastErr + "（看日志）")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return errors.New("内核启动超时（看日志）")
}

// Ping：外部控制能不能用
func (s *Supervisor) Ping(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.API+"/version", nil)
	req.Header.Set("Authorization", "Bearer "+s.Secret)
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

// Call：调内核的外部控制接口（body 为 nil 时不带正文），回 HTTP 状态码
func (s *Supervisor) Call(ctx context.Context, method, path string, body any) (int, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+s.API+path, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode, nil
}

// Test：让内核试读一份完整配置（-t），不通过就返回内核说的原因
func (s *Supervisor) Test(ctx context.Context, config []byte) error {
	dir, err := os.MkdirTemp("", "meowx-test-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return err
	}
	// geo 数据与规则集在工作目录里：试读也用它（只读）
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Paths.Binary, "-d", s.Paths.HomeDir, "-f", path, "-t")
	cmd.Env = append(os.Environ(), "SAFE_PATHS="+s.Paths.HomeDir+":"+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errors.New(lastMeaningfulLine(string(out), err.Error()))
	}
	return nil
}

func lastMeaningfulLine(out, fallback string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" && !strings.Contains(l, "test is successful") {
			if j := strings.Index(l, "msg="); j >= 0 {
				l = strings.Trim(l[j+4:], `"`)
			}
			return l
		}
	}
	return fallback
}

// Panel 调 `meowx-core panel …`，输出是 JSON（失败时 {"success":false,"error":…}）
func (s *Supervisor) Panel(ctx context.Context, args ...string) (json.RawMessage, error) {
	if err := os.MkdirAll(s.Paths.Panel, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Paths.Binary, append([]string{"panel"}, args...)...)
	cmd.Env = append(os.Environ(), s.Paths.PanelEnv()...)
	out, err := cmd.Output()
	var fail struct {
		Success *bool  `json:"success"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(out, &fail) == nil && fail.Success != nil && !*fail.Success {
		return nil, errors.New(fail.Error)
	}
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return json.RawMessage(out), nil
}

// PanelError：panel 子命令以非 0 退出时内核写的出错对象（{"success":false,"error":…,"http_status"?}）
type PanelError struct {
	Msg        string
	HTTPStatus int // 主控回的状态码（内核给了才有）
}

func (e *PanelError) Error() string { return e.Msg }

// PanelInput 调 `meowx-core panel …`，stdin 作为它的标准输入（请求体走标准输入的子命令，如 local-rules preview|sync）。
// 与 Panel 不同：退出码 0 时输出原样交回，哪怕里面的 success 是 false——原因在应答的其它字段里（subscription.reason…），
// 由调用方看；退出码非 0 时回 *PanelError。
func (s *Supervisor) PanelInput(ctx context.Context, stdin []byte, args ...string) (json.RawMessage, error) {
	if err := os.MkdirAll(s.Paths.Panel, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Paths.Binary, append([]string{"panel"}, args...)...)
	cmd.Env = append(os.Environ(), s.Paths.PanelEnv()...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return json.RawMessage(out), nil
	}
	var fail struct {
		Error      string `json:"error"`
		HTTPStatus int    `json:"http_status"`
	}
	if json.Unmarshal(out, &fail) == nil && fail.Error != "" {
		return nil, &PanelError{Msg: fail.Error, HTTPStatus: fail.HTTPStatus}
	}
	// 没按约定写出错对象（很老的内核、启动就失败）：把它说的最后一句带出来
	return nil, &PanelError{Msg: lastMeaningfulLine(stderr.String()+"\n"+string(out), err.Error())}
}

// Reload 让正在跑的内核不重启进程地换上一份新配置：外部控制的 `PUT /configs`，配置原文放在 payload 里（不带 force）。
// 内核先整份解析，解析不过回 400 + 原因、运行中的配置原样不动；解析过了才换上规则 / 节点 / 代理组 / DNS 解析器。
// 不带 force 时代理端口的监听不重建，TUN 设置没变也不重建，已经建立的连接不会因此断开
// （例外是内核自己的行为：订阅里用了 proxy-providers 时，经代理集里节点的连接会被关掉重连）。
// 返回的错误是内核说的原文。
func (s *Supervisor) Reload(ctx context.Context, config []byte) error {
	body, err := json.Marshal(map[string]string{"payload": string(config)})
	if err != nil {
		return err
	}
	// 换配置时内核要重新载入规则集 / 代理集，大的订阅要几秒
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://"+s.API+"/configs", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("内核的控制接口不通：%w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	var fail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &fail) == nil && fail.Message != "" {
		return errors.New(fail.Message)
	}
	return fmt.Errorf("内核拒绝了新配置（HTTP %d）", resp.StatusCode)
}
