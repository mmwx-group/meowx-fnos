#!/bin/bash
# 编内核：scripts/build-core.sh <amd64|arm64> <输出路径>
# meowx-core 按 CORE_REF 拉源码（缓存在 .cache/meowx-core，MEOWX_CACHE 可改；开发时可用 MEOWX_CORE_SRC 指向本地检出），有补丁时打上
# patches/core/*.patch（-p3），tag 同 OpenWrt 版：喵窝用官方 tailscaled，内核不带 tailscale。
# 以前的补丁 003–006（喵窝入网、GGY 设置存文件、账户订阅挂在订阅域名上）都已并进 meowx-core。
# 007 补齐 Mkcloud 加白，008 补齐同源设备订阅。固定版本自带对应命令后跳过。
# CORE_REF = meowx-core v0.6.3 = 64582fd（v0.5.7 多了 panel extras 子命令（节点页的三网回程奖牌与解锁结论，按运行配置认节点）；
# v0.5.8 连主控先试 IPv4，连不上才用 IPv6；v0.5.9 多了 panel local-rules 子命令（本地规则同步到主控）；
# v0.6.0 多了管理员自选转发链入口：/meowx/entries 的 candidates / pin / probe 接口与固定自动解除的 hook；
# v0.6.1 复用节点集解析与按来源名称覆写前置代理、TUN 描述符原子设置 O_CLOEXEC；
# v0.6.2 po0 被限流（429）时沿用上一轮够新的结果，多了 panel po0 panel-set / panel-reset（主控下发的 po0 在本机修改）；
# v0.6.3 po0 加白支持 v2 接口（按上报地址分版本），主控 po0_changed 推送后立刻重拉）。Actions 从 GitHub 拉源码
set -euo pipefail
GOARCH="${1:?amd64 | arm64}"
OUT="${2:?输出路径}"
CORE_REPO="https://github.com/mmwx-group/meowx-core.git"
CORE_REF="${CORE_REF:-64582fd}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
REPO="${MEOWX_CORE_SRC:-${MEOWX_CACHE:-$ROOT/.cache}/meowx-core}"
if [ -z "${MEOWX_CORE_SRC:-}" ]; then
    [ -d "$REPO/.git" ] || git clone -q "$CORE_REPO" "$REPO"
    git -C "$REPO" fetch -q origin
fi
# 开发者的源码路径也可能是 git worktree。只导出固定提交，不复制它的 .git 指针或改动检出。
SRC="$(mktemp -d)"
trap 'rm -rf "$SRC"' EXIT
git -C "$REPO" archive "$CORE_REF" | tar -xf - -C "$SRC"
for p in "$ROOT"/patches/core/*.patch; do
    [ -e "$p" ] || continue
    if [[ "$p" == */007-mkcloud-ip.patch && -f "$SRC/meowx_mkcloud.go" ]]; then
        continue
    fi
    if [[ "$p" == */008-subscription-device.patch && -f "$SRC/meowx_subscription_device.go" ]]; then
        continue
    fi
    # A local core override may already include the exact relay-user change.
    if [[ "$p" == */009-relay-user.patch ]] && git -C "$SRC" apply -p3 --reverse --check "$p" 2>/dev/null; then
        continue
    fi
    git -C "$SRC" apply -p3 "$p"
done

VERSION="meowx-fnos-$(git -C "$REPO" rev-parse --short "$CORE_REF")"
(cd "$SRC" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath \
    -tags with_gvisor,no_easytier,no_tailscale,no_zerotier \
    -ldflags "-s -w -X github.com/metacubex/mihomo/constant.Version=$VERSION" \
    -o "$OUT" .)
echo "$OUT ($VERSION)"
