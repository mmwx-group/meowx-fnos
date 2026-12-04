# 网页管理界面

`agent/web/`，经 `go:embed web` 嵌进 meowx-agent，端口 7899。没有构建步骤、不连 CDN：纯 HTML + CSS + 原生 ES 模块，
框架是随包带的 Preact + htm 单文件发布版（`vendor/preact-htm.js`，即 htm 3.1.1 的 `preact/standalone.module.js`，
Preact MIT / htm Apache-2.0，许可证在 `vendor/`）。改了网页要重新编 agent。

## 文件

| 文件 | 内容 |
|---|---|
| `index.html` / `app.css` | 外壳与全部样式（品牌 token 照 OpenWrt 版 meowx.css / 客户端 Theme.swift，跟随系统深浅色） |
| `js/app.js` | 顶栏、页签（`#锚点` 记当前页）、登录框、全局横条（连不上控制服务、透明代理试用倒计时 +「保留设置」） |
| `js/api.js` | 请求封装：出错抛 `ApiError`（`message` = 回包的 `error` / `message`），401 切到登录框 |
| `js/store.js` | 几页共用的状态：运行状态（每 3 秒，含 `GET /api/proxy` 的试用状态）、订阅列表、主控账户、提示条 |
| `js/ui.js` | 元件：卡片、表单行、开关、分段、按钮（返回 Promise 时自动转圈）、列表输入、弹窗、用量条、设置表单 |
| `js/testurl.js` | 节点延迟测试地址的规则（跟随订阅 / 预设 / 自定义、校验、按地址取延迟记录），纯函数 |
| `js/entries.js` | 主控指定入口（入口覆盖）：内核 `/meowx/entries` 的回包 →「节点名 → 条目」与提示文字，纯函数。节点页用它给有覆盖的节点（与组头「当前」那行）画分叉小标：入口 IP 不直接写在格子里，悬停看 `title`、点小标在格子里展开——主控给了入口服务器名称（管理员账号登录时才有）写「名称（IP）」，否则只写 IP，后面是切换时间。入口表跟着节点数据一起取（进页、点刷新、切换节点 / 整组测速后），不另起定时器；内核不带 `nodes` 字段（老内核）或接口报错时什么都不显示。管理员账号登录时记录带 `candidates`：小标点开是选转发链入口的气泡（`js/pages/entrypick.js`，规格 miaomiaowuC/Design/entry-pick.md §3）——「跟随主控」+ 入口组各成员（主控在用、IP、本机 + 到出口的延迟，打开时测一次本机延迟），选一个就把这台 NAS 固定到它，同一条链上的节点小标换成图钉；固定的入口被自动回退时（内核经 hook 告诉控制服务，`/api/status` 的 `entry_pin`）全局弹提醒，「换一个入口」回到节点页打开那条链的气泡 |
| `js/nodeextras.js` | 节点的三网回程奖牌与解锁检测结论：`GET /api/node-extras` 的回包 →「节点名 → {medal, routes, unlocks}」、解锁的全部 / 部分 / 未解锁口径（信息类服务不进分子分母）、服务目录与分类、状态文字，纯函数（口径照 MeowX 客户端的 MedalBadge.swift / UnlockBadge.swift）。节点页在节点名旁（与组头「当前」那行）画无底的星（金 / 银）与锁（绿 / 橙开锁、灰闭锁），点开整页唯一的气泡看三网回程或各服务解锁情况，点外面 / Esc 关。不和节点数据一起等（主控慢时节点先出来），进页、点刷新时取，控制服务缓存 10 分钟；没登录主控时什么都不显示，拉取失败时工具栏写一句、小标留着上次的 |
| `js/localrules.js` | 本地规则（规格 miaomiaowuC/Design/local-rules.md）：去向文字 / 颜色、「这条连接命中哪条规则」、`/api/local-rules` 的请求（回包的视图放进共用状态 `localRules`，连接页与本地规则页看同一份）。连接页每行的「选去向」点开弹窗（仅此域名 / 含子域名 + 直连 / 代理 ▾ / 拒绝，「代理」展开代理组菜单，选一项立刻保存；已有规则的行直接显示现在的去向）；本地规则页是列表 + 添加 / 编辑 + 「同步到主控…」（先预览、确认后写入，删掉已同步的规则时问要不要也从主控删）。规范化、规则落到哪个目标、同步状态都由控制服务算，网页只显示 |
| `js/pages/*.js` | 十二个页签：概览 / 订阅 / 节点 / 测速 / 混入设置 / 透明代理 / 喵窝 / 连接 / 本地规则 / 日志 / 辅助功能（「加白」一组：po0、GGY、AkileCDN 白名单）/ 设置 |

## 设置怎么存

`PUT /api/settings` 是整份替换，几页各管一部分（混入设置 = `mixin`、透明代理 = `proxy`、设置页 = 自动更新间隔 / 检查配置、
概览的出站模式 = `mixin.mode`、网页密码 = `web.password`、节点页的测速地址 = `test_url`；本地规则 `local_rules` 不走这里，由 `/api/local-rules` 单独改，整份替换时保留）。表单（`useSettingsForm`）载入时记一份原样，保存时先取最新整份再
三方合并：这页没动过的字段用服务端最新的，动过的用表单里的——别的页签同时改的（例如概览里切了出站模式）不会被这页的旧值盖回去。
页面切走再切回时，没改过的表单重新载入；有没保存的修改时关页会提醒。混入设置 / 透明代理保存即套用（重启内核；本地规则例外，改了只让内核热重载、不重启），
设置页、出站模式与测速地址只存（`?apply=0`）。

## 本地预览

```sh
cd ../meowx-core && go build -o /tmp/meowx-core-darwin .        # 依赖下载去掉代理环境变量、GOPROXY=https://proxy.golang.org,direct
cd agent && MEOWX_DATA=/tmp/meowx-ui-data MEOWX_CORE=/tmp/meowx-core-darwin go run .
```

浏览器开 http://localhost:7899 。Mac 上旁路由 / TUN 不会真的生效（旁路由回「只在 Linux 上可用」）。AkileCDN 白名单联调时让 meowx-core 带着
`MEOWX_AKILE_API=<本机假接口>`（别拿真 Key 对着 cdnapi.akile.ai 试，PUT 会真的改掉白名单）。
