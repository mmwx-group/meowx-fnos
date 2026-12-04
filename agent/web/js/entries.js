// 主控指定入口（入口覆盖，规格 miaomiaowuC/Design/entry-realtime.md §2.2 / §6）：内核 GET /meowx/entries 的回包 → 节点页的小标。
// 纯函数，不依赖界面框架
import { relativeTime } from './util.js';

// 回包（{entries:[…]}）里生效中（active）、有入口 IP、带 nodes（用到这条覆盖的节点名）的条目；
// 老内核没有 nodes 字段、接口报错（传进来 null）、内核没起时得到空列表，界面什么都不显示
export function entryRecords(resp) {
    const list = Array.isArray(resp) ? resp : Array.isArray(resp?.entries) ? resp.entries : [];
    return list.filter((e) => e && e.active === true && Array.isArray(e.ips) && e.ips.length > 0 && Array.isArray(e.nodes));
}

// 回包 →「节点名 → 条目」的 Map（节点名是任意字符串，不用普通对象：免得撞上 toString 这类原型上的名字）
export function entryIndex(resp) {
    const index = new Map();
    for (const e of entryRecords(resp)) {
        for (const name of e.nodes) {
            if (typeof name == 'string' && !index.has(name)) {
                index.set(name, e);
            }
        }
    }
    return index;
}

// 一条覆盖里给人看的两部分：各入口的写法、切换时间。
// 主控给了入口服务器名称（names：IP → 名称，只有管理员账号登录主控时才有）的写「名称（IP）」，没有的只写 IP
function entryParts(entry) {
    const names = entry.names && typeof entry.names == 'object' ? entry.names : {};
    const ips = entry.ips.map((ip) => (typeof names[ip] == 'string' && names[ip] ? `${names[ip]}（${ip}）` : ip));
    // updatedAt 是毫秒（本机换上这份入口的时刻）；一分钟以内 relativeTime 给「刚刚」，写成「刚刚切换」
    const ago = +entry.updatedAt > 0 ? relativeTime(entry.updatedAt / 1000) : '';
    return { ips, at: !ago ? '' : ago == '刚刚' ? '刚刚切换' : `切换于 ${ago}` };
}

// 一行的提示文字（title）：「主控指定入口 香港入口 A（203.0.113.11）, 203.0.113.12 · 切换于 3 分钟前」
export function entryTip(entry) {
    const { ips, at } = entryParts(entry);
    return `主控指定入口 ${ips.join(', ')}${at ? ' · ' + at : ''}`;
}

// 点开后格子里分行写的同一份内容：标题、每个入口一行、切换时间
export function entryLines(entry) {
    const { ips, at } = entryParts(entry);
    return ['主控指定入口', ...ips, at].filter(Boolean);
}

// ---------- 管理员自选转发链入口（规格 miaomiaowuC/Design/entry-pick.md §2 / §3） ----------
// 主控只给管理员账号的连接带 candidates（这条链入口组的全部成员）：有它节点页的分叉小标点开是选择列表，
// 可以把这台 NAS 固定到其中一个入口（内核 PUT / DELETE /meowx/entries/pin）；没有它（普通用户）维持上面那套。
// 文字与 MeowX iOS / Mac、meowC 一致，「这台设备」写成「这台 NAS」（经过它的局域网设备都跟着走这个入口）。

// 这条覆盖能不能选入口：带候选、知道是哪条链
export function canPick(entry) {
    return !!entry && Array.isArray(entry.candidates) && entry.candidates.length > 0 && +entry.chainId > 0;
}

// 本机固定的入口 IP（没固定回空串）
export function pinnedIp(entry) {
    return typeof entry?.pinned?.ip == 'string' ? entry.pinned.ip : '';
}

// 同一条链（同一主控、同一 chainId）的全部记录：一条链可能有 v4 / v6 两个入口键，在用的入口取它们的并集
export function chainRecords(records, entry) {
    const same = (records || []).filter((e) => e.chainId == entry.chainId && (e.source || '') == (entry.source || ''));
    return same.length ? same : [entry];
}

// 入口 IP 的名字：候选里的 name，其次 names 表；都没有回空串
export function nameOf(entry, ip) {
    const c = (entry.candidates || []).find((x) => x.ip == ip);
    if (c && typeof c.name == 'string' && c.name) {
        return c.name;
    }
    const n = entry.names && typeof entry.names == 'object' ? entry.names[ip] : '';
    return typeof n == 'string' ? n : '';
}

const labelOf = (entry, ip) => nameOf(entry, ip) || ip;

// 主控在用的入口（发布集合，各记录 ips 的并集）
export function inUseIps(records) {
    const out = [];
    for (const e of records) {
        for (const ip of e.ips || []) {
            if (!out.includes(ip)) {
                out.push(ip);
            }
        }
    }
    return out;
}

const STRATEGY_LABEL = {
    round_robin: '轮询', lowest_latency: '最低延迟优先', priority: '主备', least_conn: '最少连接',
    weighted: '加权', percentage: '按剩余流量', cycle: '按周期',
};

// 入口组策略原文 → 中文；不认识的原样
export function strategyLabel(strategy) {
    const s = String(strategy || '').trim();
    return STRATEGY_LABEL[s] || s;
}

// 标题下一行小字：「转发链入口 · 香港入口组 · 最低延迟优先」（没有组名 / 策略就省掉那一段）
export function pickSubtitle(entry) {
    return ['转发链入口', entry.group || '', entry.strategy ? strategyLabel(entry.strategy) : ''].filter(Boolean).join(' · ');
}

// 「跟随主控」那一行的副标题
export function followSubtitle(entry, records) {
    return `主控现在用：${inUseIps(records).map((ip) => labelOf(entry, ip)).join('、')}，换入口时自动跟上`;
}

// 底部说明：没固定 / 固定了 pinnedName
export function pickFootnote(pinnedName) {
    return !pinnedName
        ? '入口上线、卸载或故障时主控会切换，这台 NAS 跟着换。选一个入口可以只让这台 NAS（经过它的设备都走这个入口）固定走它，方便测线路。'
        : `只改这台 NAS（经过它的设备都走这个入口）：新连接马上走「${pinnedName}」，主控再换入口这里不跟。它被主控判定不可用时，自动回到跟随主控并提醒你。`;
}

// 节点上图钉小标的提示：「固定 深圳入口 C」
export function pinnedLabel(entry) {
    const ip = pinnedIp(entry);
    return ip ? `固定 ${labelOf(entry, ip)}` : '';
}

// 小标的提示文字（title）：固定了写固定的入口；能选的加一句「点击选择入口」
export function pickTip(entry) {
    const ip = pinnedIp(entry);
    if (ip) {
        return `本机固定入口 ${labelOf(entry, ip)}（${ip}）· 点击选择入口`;
    }
    return entryTip(entry) + (canPick(entry) ? ' · 点击选择入口' : '');
}

// 一个候选行右边的两行：总延迟 + 「本机 X + 到出口 Y」，tier 定颜色（< 80 good、80–200 mid、超过 200 / 超时 bad）。
// local：undefined = 还在测，null = 超时 / 连不上，数字 = 毫秒
export function latencyView({ healthy, local, exitMs }) {
    if (!healthy) {
        return { total: '异常', split: '主控判定不可用', tier: 'unhealthy' };
    }
    const exit = Number.isFinite(exitMs) ? exitMs : null;
    const exitText = exit == null ? '到出口未知' : `到出口 ${exit}`;
    if (local === undefined) {
        return { total: '…', split: `本机测量中 · ${exitText}`, tier: 'pending' };
    }
    if (local === null) {
        return { total: '超时', split: exit == null ? '本机超时 · 到出口未知' : `本机超时 + 到出口 ${exit}`, tier: 'bad' };
    }
    if (exit == null) {
        return { total: `${local} ms`, split: `本机 ${local} · 到出口未知`, tier: tierOf(local) };
    }
    const total = local + exit;
    return { total: `${total} ms`, split: `本机 ${local} + 到出口 ${exit}`, tier: tierOf(total) };
}

const tierOf = (ms) => (ms < 80 ? 'good' : ms <= 200 ? 'mid' : 'bad');

// 内核 POST /meowx/entries/probe 的回包 [{ip, ms?, exitMs?}] →「IP → {local: 毫秒 | null（超时）, exitMs?}」。
// exitMs 是内核测的同时向主控现拉的到出口延迟（拉不到时是它手上记着的）；老内核不带，用覆盖记录里的
export function probeMap(resp) {
    const out = new Map();
    for (const r of Array.isArray(resp) ? resp : []) {
        if (r && typeof r.ip == 'string') {
            out.set(r.ip, { local: Number.isFinite(r.ms) ? r.ms : null, exitMs: Number.isFinite(r.exitMs) ? r.exitMs : undefined });
        }
    }
    return out;
}

// 选择列表的各行：候选按入口组成员顺序；probe = probeMap 的结果（null = 还没测过），measuring = 正在测。
// 测完了却不在结果里的（测的时候它还不健康）当超时
export function pickRows(entry, records, probe, measuring = false) {
    const using = inUseIps(records);
    const pinned = pinnedIp(entry);
    return entry.candidates.map((c) => {
        const healthy = c.healthy === true;
        const p = probe?.get(c.ip);
        const local = !healthy || measuring || probe == null ? undefined : p ? p.local : null;
        const exitMs = p && p.exitMs !== undefined ? p.exitMs : c.exitMs;
        return {
            ip: c.ip,
            label: labelOf(entry, c.ip),
            inUse: using.includes(c.ip),
            healthy,
            selected: pinned == c.ip,
            latency: latencyView({ healthy, local, exitMs }),
        };
    });
}

// 自动回退的提醒（控制服务 /api/status 的 entry_pin）：标题、正文（时间按本机时区 HH:mm）
export function releaseText(notice) {
    const label = notice.name || notice.ip;
    const t = new Date(+notice.at > 0 ? +notice.at : Date.now());
    const hm = `${String(t.getHours()).padStart(2, '0')}:${String(t.getMinutes()).padStart(2, '0')}`;
    const now = Array.isArray(notice.following) && notice.following.length ? notice.following.join('、') : '主控的入口';
    return {
        title: `${label} 不可用`,
        body: `主控 ${hm} 判定它不通。这台 NAS 已回到跟随主控，现在走${now}。它恢复后不会自动再固定回去。`,
    };
}
