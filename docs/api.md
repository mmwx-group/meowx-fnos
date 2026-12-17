# 控制服务 API（网页界面用）

全部在 `http://<NAS>:7899/api/…`，JSON。出错时 HTTP 4xx/5xx + `{"error": "中文原因"}`；
有些操作「做成了但套用失败」时是 200 + `{"…": …, "error": "原因"}`，界面要把 `error` 显示出来。

设置了网页密码（`settings.web.password`）时，除 `GET /api/status`、`POST /api/login` 外都要先登录（Cookie `meowx_session`），没登录回 401。

## 状态与服务

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/status` | `{version, need_login, platform, edition, enabled, profile, core: {running, started_at, error, restarts}, error, mixed_port}`；`need_login` 为真时只有前四项。`platform` = `fnos` / `docker` / `synology` / `qnap` / `ugreen`（环境变量 `MEOWX_PLATFORM`），`edition` 是显示名（「飞牛 NAS 版」「群晖 Docker 版」…） |
| POST | `/api/login` | `{password}` → 设 Cookie |
| POST | `/api/service` | `{action: "start"\|"stop"\|"restart"}`；start / stop 会改开关并存盘 |
| GET | `/api/settings` | 整份设置（结构见 `agent/internal/store/settings.go`，JSON 键是 snake_case）。`test_url` = 节点页手动测延迟的地址：空（缺省）= 跟随订阅，测某个组用这个组写的 `url`（内核回的 `testUrl`），没写的用内置默认 `https://www.gstatic.com/generate_204`；填了就一律用它。只接受带主机名的 http / https 地址，`PUT` 时不合法回 400 |
| PUT | `/api/settings` | 整份替换；默认存完立刻套用（`?apply=0` 只存）。回 `{settings, trial, error?}`；打开或改了透明代理时**套用之前**就进试用期，套用失败也会到点自动关 |
| GET | `/api/runconfig` | 当前在跑的运行配置（YAML 文本，只读看） |
| GET | `/api/logs?after=<序号>&source=core\|agent` | 日志增量：`[{seq, time(ms), source, text}]`，界面每 2 秒拿一次 `after=上次最大 seq` |
| DELETE | `/api/logs` | 清空 |
| GET | `/api/speedtest/history` | 网络测速记录 `{records: [...]}`（新的在前，最多 50 条；每条的内容由网页定）。测速本身经 `/api/core/meowx/speedtest`（内核的测速接口：GET 进度、POST `start` / `stop`）|
| POST | `/api/speedtest/history` | 记一条（JSON 对象，至多 4KB），回全部记录 |
| DELETE | `/api/speedtest/history` | 清空测速记录 |
| PATCH | `/api/speedtest/history/{id}` | `{board: {…} | null}`：把这条记录（按记录里的 `id`）的测速榜状态写回 / 去掉，回全部记录 |
| GET | `/api/speedtest/board` | 测速榜设置 `{asked, upload, install_id}`（同意与否、本机随机身份，存 `/data/speedboard.json`）。上传本身经 `/api/core/meowx/speedtest/board`（内核经测速用的同一个出站发） |
| PUT | `/api/speedtest/board` | `{upload: bool}` 记下同意 / 不同意 |
| POST | `/api/speedtest/board/reset` | 换一个 install_id |
| POST | `/api/speedtest/grant` | `{payload_hash}`：登录了主控账户时经 `meowx-core panel speedtest-grant` 要上传凭证，回 `{grant}`（拿不到为空串，网页就匿名传） |
| POST | `/api/internal/subscription-changed/{token}` | 内核的 hook，按正文的 `kind` 分：`entry_pin_released` = 管理员固定的入口被自动回退（记下来给网页提示，见下面「内核 REST」一节，**不**重拉订阅）；`po0_changed`（`{kind, base}`，规格 miaomiaowuC `Design/po0-v2-clients.md` §5）= 主控的 po0 加白配置可能变了：开着 po0 加白就后台重拉列表，实际上报的地址变了才重载并补报一次；`subscription_changed` 或没有 `kind`（老内核）= 订阅变更回调（`{key, rev, base}`）；认不出的 `kind` 忽略。订阅变更：只认本机回环来源 + 控制服务每次启动随机生成、交给内核的凭证，不走网页密码；后台重拉相符的订阅（推送触发，带 `mmwx-refresh: push`），在用的那份重新套用。主控实时通道（入口即时切换 + 订阅自动更新，规格 miaomiaowuC/Design/entry-realtime.md）由控制服务在内核起来、登录 / 退出、订阅增删改后经 `PUT /meowx/realtime` 交给内核 |
| GET | `/api/update[?refresh=1]` | 检查新版本（`dl.miaomiaowux.com/meowx/latest.json` 的 `platforms.fnos`，Docker 版读 `platforms.docker`，缓存一小时）：`{current, latest, has_update, released_at, notes_url, download_url, size, image, can_install, reason, updating, last_error, error, checked_at}`；`can_install` 为假时 `reason` 说原因、界面给 `download_url` 让用户手动安装。Docker 版 `can_install` 一律为假，`image` 是清单里的镜像名、`download_url` 是离线镜像 |
| POST | `/api/update` | 一键更新（只有飞牛版）：下载新版安装包、校验 sha256、交给飞牛应用中心升级（`/rpc/v1` 的暂存 + update 任务），回 `{ok, version}`；之后应用中心停掉 MeowX、换上新版再启动，界面看 `/api/status` 的 `version` 变了就刷新 |

## 透明代理

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/proxy` | 试用状态 `{pending, deadline(秒)}`：打开或改了透明代理后进试用期，到 `deadline` 没确认就自动关 |
| POST | `/api/proxy/keep` | 确认保留 |
| GET | `/api/host` | 宿主机网卡 `{Physical: [{name, subnets, up}], Bridges: [...]}`，透明代理页选局域网入口用 |

`PUT /api/settings` 的回包多一个 `trial`（同 `GET /api/proxy`）。设置语义：`proxy.host_proxy` = NAS 本机、`container_proxy` = 其它容器（都走 TUN；
`tcp_mode` 只对它们有效：`tun` 或 `redirect`），`lan_proxy` = 旁路由（局域网设备把网关指向 NAS，走 TPROXY，与 `tcp_mode` 无关），
`lan_interfaces` 空 = 全部物理网卡。旁路由只代理 IPv4（第一版）。代理其它容器时，容器发布到外面的端口可能受影响，界面上要提示。

## 订阅

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/profiles` | `{profiles: [Profile], active: "<id>"}` |
| POST | `/api/profiles` | `{url, name?, use?}` 添加并下载；`use` 或还没有在用的就切过去。回 `{profile, error?}` |
| POST | `/api/profiles/upload?name=&use=1` | 正文是配置文件原文（YAML） |
| PATCH | `/api/profiles/{id}` | `{name?, url?, info_url?, user_agent?}` |
| DELETE | `/api/profiles/{id}` | 删的是在用的那份时停内核（同退出登录） |
| POST | `/api/profiles/{id}/update` | 重新下载；在用且在跑时重载。回 `{profile, error?}`（失败时旧副本保留，`profile.error` 也有原因） |
| POST | `/api/profiles/{id}/use` | 切过去（没开的顺手开）；起不来就退回原来的选择 |
| GET | `/api/profiles/{id}/content` | 订阅原文 |

Profile：`{id, name, url?, info_url?, user_agent?, from_panel?, updated_at(秒), update_interval(小时), used, total, expire(秒), error?}`。
`url` 为空 = 本地上传的、不能刷新。`from_panel` = 从主控账户导入的（退出登录时会删）。

## 主控账户（经 `meowx-core panel …`，返回体就是它的 JSON 原样）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/panel` | 登录状态（`panel status`） |
| POST | `/api/panel/login` | `{link}`：主控网页「登录客户端」给的 `miaomiaowu://login?…` 链接。回 `panel login` 的 JSON，另加 `imported`（登录时自动导入的订阅：当前没在用订阅、账户下恰好一份时才有）或 `import_error`；登录后在后台拉一次 po0 列表、补报一次白名单 |
| GET | `/api/panel/profile` | 向主控重取昵称 / 头像（`panel profile`），只在用户点「刷新」时调 |
| POST | `/api/panel/logout` | 退出；删掉从主控导入的订阅（在用的删掉后停内核） |
| GET | `/api/panel/subscriptions` | 账户下的订阅（`panel subscriptions`） |
| POST | `/api/panel/import` | `{url, name}` 导入账户下的一份并切过去 |
| GET | `/api/node-extras` | 节点页的三网回程奖牌与解锁检测结论（`panel extras <运行配置>`，见下）；`?force=1` 强制重拉 |
| POST | `/api/panel/po0` | `{action: status\|enable\|disable\|fetch\|add\|add-v2\|note\|remove\|panel-set\|panel-reset, address?, service_id?, token?, index?, note?, key?, version?, slot?, enabled?}`：自己添加的 `add` 给 `address`（v1 接口）、`add-v2` 给 `service_id`（字符串，v2 接口，规格 miaomiaowuC `Design/po0-v2-clients.md`）；每台带上一次上报的结果 `result`，自定义的带 `note`（备注，最多 40 字，空 = 清除）；`enable` / `add` / `add-v2` 之后后台补报一次。`panel-set` / `panel-reset`：主控登记的一台在本机修改 / 恢复（规格 miaomiaowuC `Design/po0-panel-override.md`，只改本机上报、不回写主控）——`key` 取 `panel[].key`；`version`（`v1` / `v2`）/ `address` / `service_id` / `slot` / `enabled` 不给 = 保持当前有效值，`token` 空 = 不改，`slot` 为 `""` = 不带槽位；`panel[]` 每台带 `key` / `enabled` / `modified` / `origin`（主控原值）/ `override`（本机修改，token 脱敏）；新内核每台（`panel[]` 与 `custom[]`）另带 `version`、`service_id`，`panel[]` 选中的版本缺东西所以不报时带 `missing`（`address` / `service_id` / `token`）；实际上报的地址变了才重载，内核回 `report_now` 时后台补报一次 |

`GET /api/node-extras` 回 `{logged_in, features: {return_routes, unlock_check}, nodes: {节点名: {medal?, routes?, unlocks?}}, failed?, fetched_at?, error?}`：
内核先问主控 `/user/features`，开着才拉 `/user/return-routes`、`/user/unlocks`，按运行配置里的节点认（名字相同优先，对不上按 type / server / port）；
`failed` 是主控那边没拿到的部分。没登录主控时 `logged_in: false`、`nodes` 为空。结果在内存里缓存 10 分钟，运行配置或登录状态变了作废；
同一时间只跑一次，并发请求等同一次；失败时 `nodes` 保留上一次成功的结果、`error` 写原因，失败后 1 分钟内不重试（`force` 除外）。

## GGY 加白

`POST /api/panel/ggy` `{action: status|enable|disable|add|note|remove|report, token?, index?, note?}`：与主控账户无关、没登录也能用；`token` 可以是整条分享链接；每个 token 带 `note`（备注）与上一次的结果 `result`。

## AkileCDN 白名单

`POST /api/panel/akile` `{action, key?, port?, rule_id?, name?, label?, index?}`，回 `meowx-core panel akile …` 的 JSON（Key 只回脱敏写法）。
与主控账户无关、没登录也能用；规格同各端（五端共用规格 §8）。

| action | 参数 | 说明 |
|---|---|---|
| `status` / `enable` / `disable` | | 打开开关时当场查出口 IP、把全部节点写一次 |
| `setkey` / `clearkey` | `key` | 合法（`ak_` 开头）才存；开着时换 Key 当场写一次 |
| `nodes` | | 订阅里的可选节点：内核在跑读运行配置，没在跑读选中的订阅 |
| `rules` | `port` | 用存着的 Key 查监听这个端口的规则（直接问 Akile，不改设置） |
| `add` | `rule_id, port, name, label` | 开关开着时当场写这一个 |
| `remove` | `index` | 删除不触发上报 |
| `report` | | 开关开着才报 |

设置存 `/data/panel/akile.json`（`MEOWX_AKILE_STATE`），每个节点上一次的结果存 `/data/panel/akile-results.json`（`MEOWX_AKILE_RESULT`，
控制服务启动时删掉，等同 OpenWrt 版的内存盘）。定时上报（同 po0 / GGY，内核在跑时每 10 分钟）带 `--timer`：出口 IP 与上一次写入的相同就跳过；
控制服务启动后的第一轮一定写。

## 喵窝

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/mesh` | `{mesh: View, lan: ["10.10.1.0/24", …]}`；`lan` 是可开放的局域网网段候选 |
| PUT | `/api/mesh` | 喵窝设置 `{enabled, force_map, host_access, networks, hostname}`：存好按设置入网 / 退出（最多一两分钟）。回 `{ok}` 或 `{error}` |
| POST | `/api/mesh/leave` | 退出喵窝：主控里删这台设备、撤掉申报的网段、关开关。回 `{ok, warning?}` |
| GET | `/api/mesh/panel` | 主控那边的喵窝信息：`{view, whitelist_direct, direct}`。`view` = `meowx-core panel mesh view`：`{success, status, devices?, devices_error?}`（status 带 `access_scope` / `in_list` / `device_limit`（0 = 不限）/ 预留的 `servers`；devices 的 `shared_devices` 里站点路由器标 `kind: "site"`、只有 `routes`）。要向主控发请求，网页只在打开页面、应用完时取 |
| PUT | `/api/mesh/whitelist` | 「白名单节点经喵窝连线」`{on}`（缺省开，存成设置里的 `whitelist_direct_off`）。生效与否变了在后台重拉在用的本主控订阅、重新生成运行配置。回 `{ok, direct}` |

View：`{settings, hostname, state: {router_id, control_url, magic_dns, sites: [{original, advertised, mapped}], advertised, hosts, error, applied_at},
panel_logged_in, daemon, backend("Running"/"NeedsLogin"…), self: Peer, peers: [Peer], control_url, advertised}`；
Peer：`{name, dns_name, ip, os, online, relay, direct, active, routes}`（`relay` 只是对端的 home DERP；`active` = 最近有往来，没有往来时网页显示「空闲」）。没登录主控时入网会失败并提示先登录；`host_access` = 喵窝里的设备能不能访问 NAS 本身（缺省开）。

## 本地规则

「这个域名走直连 / 代理 / 指定代理组 / 拒绝」（规格 miaomiaowuC/Design/local-rules.md，五端同一份）。规则存 `settings.json` 的 `local_rules`
（`[{match: "domain"|"suffix"|"ip", value, action: "direct"|"proxy"|"reject", group?}]`，顺序 = 匹配顺序、新加的在最前，上限 1000；
`group` 只对 `proxy` 有、缺省 = 跟随主代理组）。生成运行配置时排在 po0 直连之后、混入设置的自定义规则之前；指定的组不在当前配置的
`proxy-groups` 里的那条不生成规则行。只由下面这组接口改：`PUT /api/settings` 整份替换时保留原值。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/local-rules` | 视图 `{rules: [Rule], main_group, groups, max, sync: {available, reason?, name?, unsynced}}`。Rule = 存的四个字段 + `text`（`DOMAIN-SUFFIX,example.com`）、`target?`（实际的规则目标，不生效时没有）、`inactive?`（不生效的原因）、`synced`。`main_group` = 「跟随主代理组」现在走的组（兜底规则 MATCH 指向的代理组 → 第一个 select 组 → GLOBAL → 第一个组），`groups` = 可以指定的代理组（订阅里的顺序，不含 `hidden: true` 的与 GLOBAL），都按「订阅 + 设置」合成之后的配置算。`sync.available` 为假时 `reason` 说原因、`unsynced` 为 0（界面把「同步到主控…」灰掉，不显示同步状态）：没登录主控（`panel.json` 没有 `base`）「登录主控后才能同步」；没有在用的订阅或是上传的本地文件「当前没有在用的订阅」；订阅地址与 `realtime_url` 的主机名都不是主控的 `base` / `sub_base`「当前在用的不是登录的这台主控的订阅」（同内核子命令的判法；两个地址都认不出主机名时不拦，留给内核）；订阅没带订阅键（别家机场、旧主控）「这份订阅没有带订阅标识：…」。先后与说法同 MeowX 客户端 |
| PUT | `/api/local-rules` | 新增 / 改一条：`{input, match, action, group?, replacing?: {match, value}, to_front?}`。`input` 是用户输入（域名、网址或 IP），控制服务规范化（去协议头 / 用户名 / 路径 / 端口、小写、去尾点；通配符、网段、带 zone 的 v6 回 400）；输入是 IP 时按 IP 匹配。同一个（match, value）已有就原地改去向（`to_front` = 也挪到最前，连接页用），否则放最前；`replacing` = 编辑前那条。生成的规则行变了且内核在跑就**热重载**：重新生成运行配置，经内核外部控制的 `PUT /configs`（配置原文放 `payload`，不带 `force`）交给正在跑的内核——不重启进程，代理端口的监听与没变的 TUN 不重建，已有连接不断；内核换上之后才写 `config.yaml`。开关开着但内核这会儿没在跑（崩了、监管正在退避等重启）时只把新的运行配置写进 `config.yaml`（照「检查配置」的设置先让内核试读），不在这里启动内核，它下次起来读到的就是新的；开关关着只存设置。回视图；内核不认新配置时另带 `error`（内核的原文；规则已存进设置，运行中的配置与 `config.yaml` 都不动） |
| DELETE | `/api/local-rules?match=…&value=…` | 删一条（同样热重载）。回视图，另带 `was_synced`（删掉的这条同步过：界面问「也从主控删掉吗」） |
| POST | `/api/local-rules/preview` | `{on_missing: "skip"\|"main"}`：向主控预览（`meowx-core panel local-rules preview`，请求体走标准输入，`--sub-key` / `--sub-url` 取在用订阅的 `sub_key`、`url`、`realtime_url`）。回 `{reply, can_write, can_sync, digest}`：`reply` 是主控的应答原样（规格 §3），`can_write` = `subscription.ok \|\| (template_only && template.write)`，`can_sync` = 能写且有改动。不能同步回 502 + `error`：视图里那几种原因不调内核直接回，其余（登录失效、主控太旧、连不上…）是内核 / 主控的原文；随包的内核没有这个子命令时 `error` =「内核版本太旧，更新后才能同步」 |
| POST | `/api/local-rules/sync` | `{on_missing, digest}`：确认后写入（`digest` 是预览给的，本机规则或在用的订阅在预览之后变了就回 502 让用户重新预览）。回包同 preview（没有 `digest`）；成功后按应答的 `synced` 记同步状态 |
| POST | `/api/local-rules/remote-remove` | `{match, value}`：本机删掉了一条已同步的规则、用户选了也从主控删——发一次只带 `remove` 的同步。回 `{ok}` |

同步状态存 `/data/local-rules-sync.json`：`{scope: "<主控主机>|<订阅键>", entries: {"<match>:<value>": "<action>|<group>"}}`。「已同步」= 还是那份订阅、
且这条规则现在的去向与记下的一样；改了去向 / 组、换了订阅就变回未同步。

## 内核 API（节点、连接、规则、日志）

`/api/core/*` 原样转给内核的外部控制（mihomo REST API，WebSocket 也转），例如：
`GET /api/core/proxies`、`PUT /api/core/proxies/<组>` `{name}`、`GET /api/core/proxies/<节点>/delay?url=…&timeout=5000`、
`GET /api/core/connections`（或 WebSocket）、`DELETE /api/core/connections/<id>`、`GET /api/core/rules`、`PATCH /api/core/configs` `{mode}`。
内核没在跑时回 502 `{"error":"内核没在运行"}`。

`GET /api/core/meowx/entries`：主控指定的入口（入口覆盖表，规格 miaomiaowuC/Design/entry-realtime.md §2.2 / §7）`{entries: [{server, ips, ports?, names?, rev, chainId, source, updatedAt(ms), confirmedAt(ms), active, nodes?}]}`。
`names` = 入口 IP → 入口服务器名称，只有用管理员账号登录主控时才有；`nodes` = 当前配置里用到这条覆盖的节点名（老内核没有这个字段）。
节点页只认 `active` 且带 `nodes` 的条目，给这些节点画「主控指定入口」小标（`web/js/entries.js`）。
管理员自选转发链入口（规格 miaomiaowuC/Design/entry-pick.md）：用管理员账号登录主控时记录另带 `candidates`（这条链入口组的全部成员
`[{ip, name?, healthy, exitMs?}]`）、`group`、`strategy`、`pinned`（本机固定 `{ip, pinnedAt}`，没固定不出），节点页的小标点开是选入口的气泡，经同样的转发调内核：
`PUT /api/core/meowx/entries/pin` `{chainId, ip, source?}` 把这台 NAS 固定到一个健康的候选（不合规时内核回 400 `{message}`）、
`DELETE /api/core/meowx/entries/pin?chainId=<n>[&source=…]` 恢复跟随主控、`POST /api/core/meowx/entries/probe` `{chainId, source?}`
本机直连各健康候选的 TCP 建连耗时 `[{ip, ms?, exitMs?}]`（没有 `ms` = 超时）。
探测时内核同时向主控现拉一次 entry-state（限 4 秒），回包每项另带 `exitMs`（到出口延迟，拉不到用它记着的），网页的「到出口」用它。
固定的入口被主控判定异常 / 移出入口组 / 链被删掉时，内核清掉固定，并经同一个 hook 地址（下面 `/api/internal/subscription-changed/{token}`）POST
`{kind: "entry_pin_released", panel, chainId, ip, name?, group?, reason: unhealthy|removed|deleted, following: [...], ips: [...], at(ms)}`；
控制服务写一行日志，`GET /api/status` 带上最近一条 `entry_pin`（同上的字段 + 递增的 `seq`；控制服务这次启动以来，没有就不出这个键），
网页按 `seq` 只提醒打开之后才发生的。
