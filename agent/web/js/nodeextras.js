// 节点的三网回程奖牌与解锁检测结论（GET /api/node-extras，内核 `panel extras` 的结果）→ 节点页的信息按钮与气泡。
// 口径照 MeowX 客户端（miaomiaowuC App/Shared/Views/MedalBadge.swift、UnlockBadge.swift、NodeInfoBadge.swift）。纯函数，不依赖界面框架

// 解锁检测的服务目录：key 与主控 unlock_catalog.go 一一对应，顺序也一致。
// info = 地区 / 信息类（Apple 地区、Steam 货币、CDN…）：yes 只表示「测到了」，展示重点是 region
export const UNLOCK_CATEGORIES = [['streaming', '流媒体'], ['ai', 'AI'], ['other', '其他']];
const SERVICES = [
    ['netflix', 'Netflix', 'streaming'],
    ['disneyplus', 'Disney+', 'streaming'],
    ['youtube_premium', 'YouTube Premium', 'streaming'],
    ['prime_video', 'Prime Video', 'streaming'],
    ['tvb_anywhere', 'TVB Anywhere+', 'streaming'],
    ['iqiyi', 'iQIYI 国际版', 'streaming', true],
    ['bing', 'Bing', 'other', true],
    ['apple', 'Apple 地区', 'other', true],
    ['openai', 'ChatGPT', 'ai'],
    ['gemini', 'Gemini', 'ai'],
    ['claude', 'Claude', 'ai'],
    ['wikipedia', 'Wikipedia 可编辑', 'other'],
    ['google_play', 'Google Play', 'other', true],
    ['google_search', 'Google 搜索无验证码', 'other'],
    ['steam', 'Steam 货币', 'other', true],
    ['reddit', 'Reddit', 'other'],
    ['dazn', 'DAZN', 'streaming'],
    ['onetrust', 'OneTrust 地区', 'other', true],
    ['youtube_cdn', 'YouTube CDN', 'streaming', true],
    ['netflix_cdn', 'Netflix CDN', 'streaming', true],
    ['sdggge', 'SD Gundam G Generation Eternal', 'other'],
    ['spotify', 'Spotify 注册', 'streaming'],
];
const CATALOG = new Map(SERVICES.map(([key, label, category, info], i) => [key, { key, label, category, info: !!info, order: i }]));

// 目录里没有的 key（主控新加的 bybit、binance、okx…）归「其他」、名字直接用 key
export function serviceMeta(key) {
    return CATALOG.get(key) ?? { key, label: String(key), category: 'other', info: false, order: 999 };
}

export const isUnlocked = (status) => status == 'yes' || status == 'originals_only';

// 回包 → 「节点名 → {medal, routes, unlocks}」的 Map（节点名是任意字符串，不用普通对象）。
// medal 只认 gold / silver；unlocks 只留有 service 的条目；什么都没有的节点不进表
export function extrasIndex(resp) {
    const index = new Map();
    const nodes = resp && typeof resp.nodes == 'object' && resp.nodes ? resp.nodes : {};
    for (const [name, n] of Object.entries(nodes)) {
        if (!n || typeof n != 'object') {
            continue;
        }
        const medal = n.medal == 'gold' || n.medal == 'silver' ? n.medal : '';
        const routes = Array.isArray(n.routes) ? n.routes.filter((r) => r && typeof r == 'object') : [];
        const unlocks = Array.isArray(n.unlocks) ? n.unlocks.filter((u) => u && typeof u.service == 'string' && u.service) : [];
        if (medal || unlocks.length) {
            index.set(name, { medal, routes, unlocks });
        }
    }
    return index;
}

// 徽标 / 头行共用的口径：只数有「解锁 / 未解锁」二值结论的服务，信息类的 yes 只表示测到了，不进分子分母；
// 全是信息类时退回按全部条目数。level：full 全部解锁 / partial 部分解锁 / none 一个都没解锁
export function unlockSummary(entries) {
    const checkable = entries.filter((e) => !serviceMeta(e.service).info);
    const pool = checkable.length ? checkable : entries;
    const unlocked = pool.filter((e) => isUnlocked(e.status)).length;
    const total = pool.length;
    const level = total > 0 && unlocked == total ? 'full' : unlocked > 0 ? 'partial' : 'none';
    return { unlocked, total, level };
}

export const LEVEL_LABEL = { full: '全部解锁', partial: '部分解锁', none: '未解锁' };

// 结论口径：yes / originals_only / no / banned / failed（其余按检测失败）。cls 是气泡里状态文字的颜色
const STATUS = {
    yes: ['已解锁', 'is-good'],
    originals_only: ['仅自制剧', 'is-mid'],
    no: ['未解锁', 'is-muted'],
    banned: ['IP 被封禁', 'is-bad'],
};
export function statusMeta(status) {
    const [label, cls] = STATUS[status] ?? ['检测失败', 'is-muted'];
    return { label, cls, unlocked: isUnlocked(status) };
}

// 行内状态文字：普通服务「已解锁 · HK」；信息类服务 yes 时只显示 region（没有就「—」）
export function statusText(e) {
    const region = String(e.region ?? '').trim();
    if (serviceMeta(e.service).info && e.status == 'yes') {
        return region || '—';
    }
    const label = statusMeta(e.status).label;
    return region ? `${label} · ${region}` : label;
}

// 按分类分组，组内保持目录顺序（目录外的排在后面，按原顺序）；只回有条目的分类
export function unlockGroups(entries) {
    const sorted = entries.map((e, i) => [e, i])
        .sort((a, b) => serviceMeta(a[0].service).order - serviceMeta(b[0].service).order || a[1] - b[1])
        .map(([e]) => e);
    return UNLOCK_CATEGORIES.map(([key, label]) => ({ key, label, entries: sorted.filter((e) => serviceMeta(e.service).category == key) }))
        .filter((g) => g.entries.length > 0);
}

// 三网回程：固定三行「电信 / 联通 / 移动」（主控没给的那一网 route 为 null），别的运营商写在后面
const CARRIERS = [['telecom', '电信'], ['unicom', '联通'], ['mobile', '移动']];
export function routeRows(routes) {
    const rows = CARRIERS.map(([key, label]) => ({ key, label, route: routes.find((r) => String(r.carrier).toLowerCase() == key) ?? null }));
    for (const r of routes) {
        const c = String(r.carrier ?? '').toLowerCase();
        if (!CARRIERS.some(([key]) => key == c)) {
            rows.push({ key: c, label: String(r.carrier ?? '—'), route: r });
        }
    }
    return rows;
}

export const MEDAL_LABEL = { gold: '金牌', silver: '银牌' };

// ---------- 回程 + 解锁合成的信息按钮（同 MeowX iOS NodeInfoBadge.swift，2026-12-13） ----------

// 「节点小标」开关（解锁 / 回程 / 转发链入口，缺省全开）只管显示：关掉的那项当作没有。
// 回 {medal, routes, unlocks}，两项都没有了回 null（不画信息按钮、没有气泡）
export function shownExtras(info, show) {
    if (!info) {
        return null;
    }
    const medal = show.route ? info.medal : '';
    const unlocks = show.unlock ? info.unlocks : [];
    return medal || unlocks.length ? { medal, routes: medal ? info.routes : [], unlocks } : null;
}

// 信息按钮的颜色取两者里好的那一档：gold = 金牌回程或全部解锁，green = 部分解锁，gray = 只有银牌回程 / 一个都没解锁
export function infoTone(info) {
    const level = info.unlocks.length ? unlockSummary(info.unlocks).level : '';
    return info.medal == 'gold' || level == 'full' ? 'gold' : level == 'partial' ? 'green' : 'gray';
}

// 信息按钮的提示文字（title）：「金牌回程 · 部分解锁 3/5 · 点击查看回程与解锁」，只有一种数据时只写那一种
export function infoTip(info) {
    const parts = [];
    if (info.medal) {
        parts.push(`${MEDAL_LABEL[info.medal]}回程`);
    }
    if (info.unlocks.length) {
        const s = unlockSummary(info.unlocks);
        parts.push(`${LEVEL_LABEL[s.level]} ${s.unlocked}/${s.total}`);
    }
    const what = info.medal && info.unlocks.length ? '回程与解锁' : info.medal ? '三网回程' : '各服务解锁情况';
    return `${parts.join(' · ')} · 点击查看${what}`;
}
