package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// FetchDeviceSubscription 由内核按实际登录来源决定是否带设备凭据。
// URL（可能含订阅令牌）、UA 都经标准输入传递。仅显式返回 3 才走普通下载器。
func (s *Supervisor) FetchDeviceSubscription(ctx context.Context, raw, ua, mesh string, push bool) ([]byte, http.Header, bool, error) {
	if !strings.HasPrefix(raw, "https://") {
		return nil, nil, false, nil
	}
	if strings.ContainsAny(raw+ua+mesh, "\r\n") {
		return nil, nil, true, errors.New("订阅参数无效")
	}
	meta, err := os.CreateTemp("", "meowx-headers-")
	if err != nil {
		return nil, nil, true, err
	}
	defer os.Remove(meta.Name())
	_ = meta.Close()
	refresh := ""
	if push {
		refresh = "push"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Paths.Binary, "panel", "subscription-fetch", "linux", meta.Name())
	cmd.Env = append(os.Environ(), s.Paths.PanelEnv()...)
	cmd.Stdin = strings.NewReader(strings.Join([]string{raw, ua, mesh, refresh}, "\n"))
	body, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case 3:
				return nil, nil, false, nil
			case 22:
				if code, e := strconv.Atoi(string(body)); e == nil && code >= 100 && code <= 599 {
					return nil, nil, true, fmt.Errorf("设备订阅 HTTP %d，已保留原配置", code)
				}
			}
		}
		return nil, nil, true, errors.New("设备订阅未完成，请检查网络和内核版本")
	}
	h, err := os.ReadFile(meta.Name())
	if err != nil {
		return nil, nil, true, err
	}
	header, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(append(h, '\r', '\n')))).ReadMIMEHeader()
	if err != nil {
		return nil, nil, true, errors.New("订阅响应头无效")
	}
	return body, http.Header(header), true, nil
}
