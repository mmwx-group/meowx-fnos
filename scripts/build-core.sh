#!/bin/bash
# 编内核：scripts/build-core.sh <amd64|arm64> <输出路径>
# meowx-core 按 CORE_REF 拉源码（缓存在 .cache/meowx-core，MEOWX_CACHE 可改；开发时可用 MEOWX_CORE_SRC 指向本地检出），有补丁时打上
# patches/core/*.patch（-p3），tag 同 OpenWrt 版：喵窝用官方 tailscaled，内核不带 tailscale。
# 此提交已含 Miu v3、Mkcloud、同源设备订阅和中继选路，007–009 不再单独应用。
set -euo pipefail
GOARCH="${1:?amd64 | arm64}"
OUT="${2:?输出路径}"
CORE_REPO="https://github.com/mmwx-group/meowx-core.git"
CORE_REF="${CORE_REF:-9a2e92d3fc1c10c6e2946a845fe4434391cf4f7b}"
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
    git -C "$SRC" apply -p3 "$p"
done

VERSION="meowx-fnos-$(git -C "$REPO" rev-parse --short "$CORE_REF")"
(cd "$SRC" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH" go build -trimpath \
    -tags with_gvisor,no_easytier,no_tailscale,no_zerotier \
    -ldflags "-s -w -X github.com/metacubex/mihomo/constant.Version=$VERSION" \
    -o "$OUT" .)
echo "$OUT ($VERSION)"
