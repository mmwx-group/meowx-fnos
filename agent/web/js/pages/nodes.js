// 节点：代理组（经内核 API），手动选择组可点选成员；单个节点与整组测延迟（测速地址见 ../testurl.js）；
// 主控指定了入口的节点带一个分叉小标（见 ../entries.js），管理员账号登录时点开能把这台 NAS 固定到转发链的某个入口（./entrypick.js）；喵窝白名单直连的节点（生成运行配置时写了 interface-name: tailscale0，
// 见 runcfg/meshnodes.go）带「喵窝」小标；主控给了三网回程 / 解锁检测结论的节点带一颗星芒信息按钮，点开在同一个气泡里看两者（见 ../nodeextras.js）。
// 小标顺序：喵窝 → 入口 → 信息按钮；工具栏「节点小标」可分别关掉解锁 / 回程 / 转发链入口（只管显示，存在这个浏览器里）。
// 代理组卡片按宽度多列排，展开的组跨满整行
import { html, useState, useEffect, useRef, useLayoutEffect } from '../lib.js';
import { get, put, seg } from '../api.js';
import { useStore, update, toast, saveSettings } from '../store.js';
import { Card, Button, Select, TextInput, Dialog, Switch } from '../ui.js';
import { delayClass, stripPeriod } from '../util.js';
import { TEST_URL_PRESETS, effectiveTestUrl, testUrlChoice, checkTestUrl, lastDelay } from '../testurl.js';
import { entryRecords, entryIndex, entryLines, canPick, pinnedIp, pickTip } from '../entries.js';
import { EntryIcon, PinIcon, EntryPick } from './entrypick.js';
import { extrasIndex, unlockSummary, unlockGroups, statusMeta, statusText, serviceMeta, routeRows, shownExtras, infoTone, infoTip,
    LEVEL_LABEL, MEDAL_LABEL } from '../nodeextras.js';

const TIMEOUT = 5000;

// 经喵窝连接的节点：内核节点对象里出站网卡是喵窝的 tailscale0
const MESH_IFACE = 'tailscale0';

const typeNames = {
    Selector: '手动选择', URLTest: '自动选择', Fallback: '故障转移', LoadBalance: '负载均衡', Relay: '链式代理',
    Direct: '直连', Reject: '拒绝', RejectDrop: '拒绝', Pass: '跳过', Compatible: '兼容',
};

// 测速地址：跟随订阅 / 预设 / 自定义（设置 test_url，存在 NAS 上）。改了就存、不重启内核
function TestUrlPicker({ value, onSaved }) {
    const [editing, setEditing] = useState(false);
    const [text, setText] = useState('');
    const [error, setError] = useState('');
    const choice = testUrlChoice(value);
    const save = async (url) => {
        try {
            await saveSettings((s) => { s.test_url = url; }, false);
        } catch (err) {
            toast(`保存失败：${stripPeriod(err.message)}`, 'warn');
            return false;
        }
        onSaved(url);
        return true;
    };
    const openCustom = () => {
        setText(choice == 'custom' ? value : '');
        setError('');
        setEditing(true);
    };
    const pick = (v) => (v == 'custom' ? openCustom() : save(v));
    const submit = async () => {
        const r = checkTestUrl(text);
        if (r.error) {
            setError(r.error);
            return;
        }
        if (await save(r.url)) {
            setEditing(false);
        }
    };
    const options = [['', '跟随订阅'], ...TEST_URL_PRESETS, ['custom', choice == 'custom' ? `自定义：${value}` : '自定义…']];
    return html`<span class="inline testurl" title="跟随订阅：测某个组用这个组写的测速地址，没写的用内置默认（Google）；选了别的地址就一律用它">
        <span class="muted">测速地址</span>
        <${Select} value=${choice} onChange=${pick} options=${options} />
        ${choice == 'custom' && html`<${Button} small onClick=${openCustom}>修改<//>`}
        ${editing && html`<${Dialog} title="自定义测速地址" onClose=${() => setEditing(false)} actions=${html`
            <${Button} onClick=${() => setEditing(false)}>取消<//>
            <${Button} kind="primary" onClick=${submit}>保存<//>`}>
            <p class="hint">测延迟时经节点访问这个地址、量第一次回应的时间。只接受 http:// 或 https:// 开头的网址，最好是回 204 的小页面。</p>
            <form onSubmit=${(e) => { e.preventDefault(); submit(); }}>
                <${TextInput} mono value=${text} placeholder="https://…/generate_204" autofocus
                    class=${'input mono' + (error ? ' is-invalid' : '')} style="width:100%"
                    onChange=${(v) => { setText(v); setError(''); }} />
            </form>
            ${error && html`<p class="error-text">${error}</p>`}
        <//>`}
    </span>`;
}

// 气泡里两段头行的符号：无底的五角星（回程：金 / 银）、锁（解锁：全部解锁金、部分解锁绿开锁，一个都没解锁灰闭锁）。颜色在 CSS 里
const StarGlyph = ({ size = 14 }) => html`<svg viewBox="0 0 16 16" width=${size} height=${size} aria-hidden="true">
    <path d="M8 1.3 9.76 6.17 14.94 6.34 10.85 9.53 12.29 14.51 8 11.6 3.71 14.51 5.15 9.53 1.06 6.34 6.24 6.17Z"
        fill="currentColor" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round" /></svg>`;
const LockGlyph = ({ open, size = 14 }) => html`<svg viewBox="0 0 16 16" width=${size} height=${size} aria-hidden="true">
    <path d=${open ? 'M5 7.2V4.6a3 3 0 0 1 5.85-.95' : 'M5 7.2V5a3 3 0 0 1 6 0v2.2'} fill="none" stroke="currentColor"
        stroke-width="1.9" stroke-linecap="round" />
    <rect x="2.6" y="7" width="10.8" height="7.6" rx="2" fill="currentColor" /></svg>`;

// 星芒：回程 + 解锁合成的信息按钮（形状同 SF sparkles / Material auto_awesome：一颗大四角星 + 两颗小的）。
// 不用带圈的 ⓘ：带颜色时像在提示节点出了问题
const SparkleGlyph = ({ size = 14 }) => html`<svg viewBox="0 0 24 24" width=${size} height=${size} aria-hidden="true" fill="currentColor">
    <path d="M9.5 3.5Q10.4 11.1 18 12 10.4 12.9 9.5 20.5 8.6 12.9 1 12 8.6 11.1 9.5 3.5Z
        M18.5 1Q19 4.5 22.5 5 19 5.5 18.5 9 18 5.5 14.5 5 18 4.5 18.5 1Z
        M18.5 15Q18.9 17.6 21.5 18 18.9 18.4 18.5 21 18.1 18.4 15.5 18 18.1 17.6 18.5 15Z" /></svg>`;

// 节点名旁的信息按钮（info = shownExtras 的结果，没有就不画）：颜色取回程 / 解锁里好的那一档，点开同一个气泡看两者。
// inline = 组头「当前：xxx」那一行里（外面整行是展开 / 收起的按钮，里面不能再放按钮：用 span，只能鼠标点）
function InfoMark({ name, info, inline, pop, onOpen }) {
    if (!info) {
        return null;
    }
    const Tag = inline ? 'span' : 'button';
    const on = pop?.kind == 'info' && pop?.name == name && pop?.inline == !!inline;
    const tip = infoTip(info);
    return html`<span class=${'xmarks' + (inline ? ' is-inline' : '')}><${Tag} type=${inline ? null : 'button'}
        class=${`xmark is-${infoTone(info)}` + (on ? ' is-open' : '')} title=${tip} aria-label=${tip} aria-haspopup="dialog"
        aria-expanded=${on} role=${inline ? 'button' : null} onKeyDown=${(e) => e.stopPropagation()}
        onClick=${(e) => { e.stopPropagation(); onOpen(on ? null : { kind: 'info', name, inline: !!inline, anchor: e.currentTarget }); }}>
        <${SparkleGlyph} /><//></span>`;
}

// 「回程」一段：三网回程明细，电信 / 联通 / 移动各一行（线路类型 + 地区，优质线路标「优质」）
function RouteSection({ info }) {
    const rows = routeRows(info.routes);
    return html`<section class="xpop__sec">
        <div class="xpop__head">
            <span class=${`xmark is-${info.medal}`}><${StarGlyph} size=${16} /></span>
            <span class="xpop__name">回程</span>
            <span class=${`xpop__tag is-${info.medal}`}>${MEDAL_LABEL[info.medal]}</span>
        </div>
        ${info.routes.length == 0 ? html`<p class="xpop__empty">暂无三网回程数据</p>` : html`<ul class="xpop__rows">
            ${rows.map(({ key, label, route }) => html`<li key=${key} class="xpop__row">
                <span class="xpop__carrier">${label}</span>
                ${route ? html`<span class=${'xpop__route' + (route.gold ? ' is-gold' : '')}>${route.route_type || '—'}</span>
                    ${route.region && html`<span class="xpop__region">${route.region}</span>`}
                    ${route.gold && html`<span class="xpop__good">优质</span>`}` : html`<span class="xpop__route is-none">—</span>`}
            </li>`)}
        </ul>`}
    </section>`;
}

// 「解锁」一段：头行「部分解锁 x/y」（锁的颜色同信息按钮：全部解锁金、部分解锁绿、没有解锁灰）→ 按分类（流媒体 / AI / 其他）
// 列服务 + 状态（带地区）→ 页脚说明
function UnlockSection({ info }) {
    const s = unlockSummary(info.unlocks);
    return html`<section class="xpop__sec">
        <div class="xpop__head">
            <span class=${`xmark is-${s.level}`}><${LockGlyph} open=${s.level != 'none'} size=${16} /></span>
            <span class="xpop__name">解锁</span>
            <span class="xpop__tag">${LEVEL_LABEL[s.level]} ${s.unlocked}/${s.total}</span>
        </div>
        <div class="xpop__scroll">${unlockGroups(info.unlocks).map((g) => {
        const gs = unlockSummary(g.entries);
        return html`<section key=${g.key} class="xpop__cat">
                <div class="xpop__cat-head"><span>${g.label}</span><span class="xpop__count">${gs.unlocked}/${gs.total}</span></div>
                <ul class="xpop__rows">${g.entries.map((e, i) => {
            const m = serviceMeta(e.service);
            const st = statusMeta(e.status);
            return html`<li key=${e.service + i} class="xpop__row">
                        <span class="xpop__service" title=${m.label}>${m.label}</span>
                        <span class=${'xpop__status ' + (m.info ? 'is-info' : st.cls)}>${statusText(e)}</span>
                    </li>`;
        })}</ul>
            </section>`;
    })}</div>
        <div class="xpop__foot">结果来自主控，按节点真实出口推断</div>
    </section>`;
}

// 信息按钮的气泡：最上面节点名（只写一次），下面「回程」「解锁」两段；被关掉 / 主控没给的那段不出现
function InfoDetail({ name, info }) {
    return html`<div class="xpop__title" title=${name}>${name}</div>
        ${info.medal && html`<${RouteSection} info=${info} />`}
        ${info.unlocks.length > 0 && html`<${UnlockSection} info=${info} />`}`;
}

// 「节点小标」开关：解锁 / 回程 / 转发链入口，缺省全开；只管显示（数据照常拉），喵窝没有开关。
// 每个浏览器自己记（localStorage），读写失败（隐私模式、禁用存储）就用缺省、不记
const BADGE_KEY = 'meowx.nodeBadges';
const BADGE_ITEMS = [['unlock', '解锁'], ['route', '回程'], ['entry', '转发链入口']];
function loadBadgePrefs() {
    const show = { unlock: true, route: true, entry: true };
    try {
        const saved = JSON.parse(localStorage.getItem(BADGE_KEY) || '{}');
        for (const [key] of BADGE_ITEMS) {
            if (typeof saved?.[key] == 'boolean') {
                show[key] = saved[key];
            }
        }
    } catch {
        // 用缺省
    }
    return show;
}
function saveBadgePrefs(show) {
    try {
        localStorage.setItem(BADGE_KEY, JSON.stringify(show));
    } catch {
        // 不记
    }
}

// 工具栏的「节点小标」下拉：三个开关。点外面 / Esc 关
function BadgePrefs({ show, onChange, pop, onOpen }) {
    const [open, setOpen] = useState(false);
    // 节点上的气泡打开了（它的点击不往外冒）：这个下拉收起
    useEffect(() => {
        if (pop) {
            setOpen(false);
        }
    }, [pop]);
    useEffect(() => {
        if (!open) {
            return;
        }
        const close = () => setOpen(false);
        const esc = (e) => { if (e.key == 'Escape') setOpen(false); };
        document.addEventListener('click', close);
        document.addEventListener('keydown', esc);
        return () => {
            document.removeEventListener('click', close);
            document.removeEventListener('keydown', esc);
        };
    }, [open]);
    const off = BADGE_ITEMS.filter(([key]) => !show[key]).length;
    return html`<span class="badgeprefs">
        <button type="button" class=${'btn small' + (open ? ' is-open' : '')} aria-haspopup="true" aria-expanded=${open}
            title="节点名旁显示哪些小标（只影响这个浏览器）"
            onClick=${(e) => { e.stopPropagation(); onOpen(); setOpen(!open); }}>节点小标${off ? ` · 关了 ${off} 项` : ''}</button>
        ${open && html`<div class="badgeprefs__menu" role="group" aria-label="节点小标" onClick=${(e) => e.stopPropagation()}>
            ${BADGE_ITEMS.map(([key, label]) => html`<label key=${key} class="badgeprefs__row">
                <span>${label}</span>
                <${Switch} label=${label} checked=${show[key]} onChange=${(v) => onChange({ ...show, [key]: v })} />
            </label>`)}
            <p class="badgeprefs__hint">只管显示，结论照常从主控取；喵窝小标一直显示</p>
        </div>`}
    </span>`;
}

// 气泡：整页只有一个，挂在页面根上（绝对定位、按小标的位置摆，下面放不下就往上弹）；点外面 / Esc 关。
// kind：info 回程与解锁（info 是 shownExtras 的结果）/ entry 选转发链入口（children 是内容）
function ExtraPop({ pop, info, rootRef, onClose, children }) {
    const ref = useRef(null);
    const [pos, setPos] = useState(null);
    // 每次重画都重新量（选入口的气泡内容会变高），位置没变不更新
    useLayoutEffect(() => {
        const el = ref.current, root = rootRef.current, a = pop.anchor;
        if (!el || !root || !a?.isConnected) {
            onClose();
            return;
        }
        const ar = a.getBoundingClientRect(), rr = root.getBoundingClientRect();
        const w = el.offsetWidth, h = el.offsetHeight;
        const left = Math.max(0, Math.min(ar.left - rr.left - 12, rr.width - w));
        // 往下弹时第一次定下方向就不再翻（内容变高时不来回跳）
        const below = pos ? pos.below : ar.bottom + 8 + h <= window.innerHeight || ar.top - 8 - h < 0;
        const next = { left, top: below ? ar.bottom - rr.top + 8 : ar.top - rr.top - 8 - h, below };
        if (!pos || pos.left != next.left || pos.top != next.top) {
            setPos(next);
        }
    });
    useEffect(() => {
        const close = () => onClose();
        const esc = (e) => { if (e.key == 'Escape') onClose(); };
        document.addEventListener('click', close);
        document.addEventListener('keydown', esc);
        window.addEventListener('resize', close);
        return () => {
            document.removeEventListener('click', close);
            document.removeEventListener('keydown', esc);
            window.removeEventListener('resize', close);
        };
    }, []);
    const style = pos ? `left:${pos.left}px;top:${pos.top}px` : 'left:0;top:0;visibility:hidden';
    const entry = pop.kind == 'entry';
    const label = entry ? `${pop.name} 的转发链入口` : `${pop.name} 的回程与解锁`;
    return html`<div ref=${ref} class=${'xpop' + (entry ? ' is-entry' : info.unlocks.length ? ' is-wide' : '') + (pos && !pos.below ? ' is-above' : '')}
        style=${style} role="dialog" aria-label=${label} onClick=${(e) => e.stopPropagation()}>
        ${entry ? children : html`<${InfoDetail} name=${pop.name} info=${info} />`}
    </div>`;
}

function Group({ group, proxies, testSetting, open, onToggle, onReload, overrides, setOverride, entries, extras, show, pop, onPop }) {
    const [testing, setTesting] = useState(false);
    const [busyNode, setBusyNode] = useState('');
    const [tipNode, setTipNode] = useState('');   // 点开了入口提示的节点
    const testUrl = effectiveTestUrl(testSetting, group.testUrl);
    const selectable = group.type == 'Selector';
    const delayOf = (name) => (name in overrides ? overrides[name] : lastDelay(proxies[name], testUrl));

    const pick = async (name) => {
        if (!selectable || name == group.now) {
            return;
        }
        try {
            await put(`/core/proxies/${seg(group.name)}`, { name });
        } catch (err) {
            toast(`切换失败：${stripPeriod(err.message)}`, 'warn');
        }
        onReload();
    };
    const testOne = async (name) => {
        setBusyNode(name);
        try {
            const r = await get(`/core/proxies/${seg(name)}/delay?url=${encodeURIComponent(testUrl)}&timeout=${TIMEOUT}`);
            setOverride(name, r?.delay ?? 0);
        } catch {
            setOverride(name, 0);
        } finally {
            setBusyNode('');
        }
    };
    const testAll = async () => {
        setTesting(true);
        try {
            const r = await get(`/core/group/${seg(group.name)}/delay?url=${encodeURIComponent(testUrl)}&timeout=${TIMEOUT}`);
            // 回包只有测通的节点：其余记成超时
            for (const name of group.all) {
                setOverride(name, r?.[name] ?? 0);
            }
        } catch (err) {
            toast(`测速失败：${stripPeriod(err.message)}`, 'warn');
        } finally {
            setTesting(false);
            onReload();
        }
    };

    const nowDelay = group.now ? delayOf(group.now) : null;
    // 「节点小标」关掉的那项当作没有：关转发链入口 = 不画入口小标；关回程 / 解锁 = 不参与信息按钮（两个都关 = 没有信息按钮）
    const entryOf = (name) => (show.entry ? entries.get(name) : null);
    const nowEntry = group.now ? entryOf(group.now) : null;
    return html`<section class=${'card group' + (open ? ' is-open' : '')} data-group=${group.name}>
        <div class="card__head" style="margin:0">
            <button type="button" class="group__head" aria-expanded=${open} onClick=${onToggle}>
                <span class="group__chev"></span>
                <span style="min-width:0;flex:1">
                    <span class="group__name">${group.name}</span>
                    <span class="badge is-muted" style="margin-left:8px">${typeNames[group.type] || group.type}</span>
                    <div class="group__now">${group.now ? `当前：${group.now}` : ''}${nowEntry && html`<span
                        class=${'entry-mark is-inline' + (pinnedIp(nowEntry) ? ' is-pinned' : '')} role="img" title=${pickTip(nowEntry)}
                        aria-label=${pickTip(nowEntry)}>${pinnedIp(nowEntry) ? html`<${PinIcon} />` : html`<${EntryIcon} />`}</span>`}${group.now && html`<${InfoMark}
                        name=${group.now} info=${shownExtras(extras.get(group.now), show)} inline pop=${pop} onOpen=${onPop} />`}${nowDelay > 0 ? ` · ${nowDelay} ms` : ''} · ${group.all.length} 个成员</div>
                </span>
            </button>
            <div class="card__actions"><${Button} small kind="soft" onClick=${testAll} disabled=${testing}>${testing ? '测速中…' : '测速'}<//></div>
        </div>
        ${open && html`<div class="nodes">${group.all.map((name, i) => {
        const p = proxies[name];
        const d = delayOf(name);
        const on = name == group.now;
        const entry = entryOf(name);
        const tip = entry && pickTip(entry);
        const pickable = canPick(entry);   // 管理员：点开是选择入口的气泡；普通用户：在格子里展开一行
        const pinned = pinnedIp(entry);
        const tipOpen = !!entry && (pickable ? pop?.kind == 'entry' && pop?.name == name && pop?.group == group.name : tipNode == name);
        return html`<div key=${name} class=${'node' + (on ? ' is-on' : '') + (selectable ? ' can-pick' : '')} style=${`--i:${Math.min(i, 12)}`}
                role=${selectable ? 'button' : null} tabindex=${selectable ? 0 : null} aria-pressed=${selectable ? on : null}
                onClick=${() => pick(name)} onKeyDown=${(e) => (e.key == 'Enter' || e.key == ' ') && (e.preventDefault(), pick(name))}>
                <div class="node__head">
                    <div class="node__name" title=${name}>${name}</div>
                    ${p?.interface == MESH_IFACE && html`<span class="badge mesh-badge" title="经喵窝连接，不占服务器的 IP 白名单名额">喵窝</span>`}
                    ${entry && html`<button type="button" class=${'entry-mark' + (tipOpen ? ' is-open' : '') + (pinned ? ' is-pinned' : '')} title=${tip}
                        aria-label=${pinned ? '已固定入口' : '主控指定入口'} aria-expanded=${tipOpen} aria-haspopup=${pickable ? 'dialog' : null}
                        data-entry-node=${pickable ? name : null} onKeyDown=${(e) => e.stopPropagation()}
                        onClick=${(e) => {
                e.stopPropagation();
                if (pickable) {
                    onPop(tipOpen ? null : { kind: 'entry', name, group: group.name, anchor: e.currentTarget });
                } else {
                    setTipNode(tipOpen ? '' : name);
                }
            }}>${pinned ? html`<${PinIcon} />` : html`<${EntryIcon} />`}</button>`}
                    <${InfoMark} name=${name} info=${shownExtras(extras.get(name), show)} pop=${pop} onOpen=${onPop} />
                </div>
                ${tipOpen && !pickable && html`<div class="node__entry">${entryLines(entry).map((line) => html`<div>${line}</div>`)}</div>`}
                <div class="node__foot">
                    <span class="node__type">${typeNames[p?.type] || p?.type || ''}${p?.udp ? ' · UDP' : ''}</span>
                    <button type="button" class=${'delay ' + delayClass(d) + (busyNode == name || testing ? ' is-busy' : '')} title="测延迟"
                        onClick=${(e) => { e.stopPropagation(); testOne(name); }}>${d == null ? '测速' : d > 0 ? `${d} ms` : '超时'}</button>
                </div>
            </div>`;
    })}</div>`}
    </section>`;
}

// 组的顺序照 GLOBAL 的成员顺序（即配置里的顺序）；隐藏的组不列；GLOBAL 只在全局模式下列（放最前）
function groupsOf(data, mode) {
    const isGroup = (p) => p && Array.isArray(p.all);
    const order = data.GLOBAL?.all ?? Object.keys(data);
    const groups = order.map((n) => data[n]).filter((p) => isGroup(p) && !p.hidden && p.name != 'GLOBAL');
    for (const p of Object.values(data)) {
        if (isGroup(p) && !p.hidden && p.name != 'GLOBAL' && !groups.includes(p)) {
            groups.push(p);
        }
    }
    if (mode == 'global' && data.GLOBAL) {
        groups.unshift(data.GLOBAL);
    }
    return groups;
}

// 「换一个入口」（自动回退的提醒）要打开的节点：这条链上能选入口的节点，优先是某个组当前在用的
function chainNode(groups, entries, chainId, source) {
    const on = (name) => canPick(entries.get(name)) && entries.get(name).chainId == chainId && (!source || entries.get(name).source == source);
    for (const g of groups) {
        if (g.now && on(g.now)) {
            return { group: g.name, name: g.now };
        }
    }
    for (const g of groups) {
        const name = g.all.find(on);
        if (name) {
            return { group: g.name, name };
        }
    }
    return null;
}

export function Nodes({ active, go }) {
    const { status, entryFocus } = useStore();
    const running = !!status?.core?.running;
    const [data, setData] = useState(null);
    const [mode, setMode] = useState('');
    const [error, setError] = useState('');
    const [open, setOpen] = useState({});
    const [overrides, setOverrides] = useState({});
    const [testSetting, setTestSetting] = useState(null);   // 设置里的 test_url；null = 还没取到
    const [entries, setEntries] = useState(() => new Map());   // 节点名 → 主控指定的入口（入口覆盖）
    const [records, setRecords] = useState([]);   // 入口覆盖表里生效的全部记录（选入口时按链找同一条链的记录）
    const [focus, setFocus] = useState(null);   // 要打开选入口气泡的节点 {group, name}（自动回退提醒里点了「换一个入口」）
    const [extras, setExtras] = useState(() => ({ index: new Map(), error: '' }));   // 节点名 → 回程奖牌 / 解锁结论
    const [pop, setPop] = useState(null);   // 开着的气泡 {kind: info|entry, name, inline | group, anchor}
    const [show, setShow] = useState(loadBadgePrefs);   // 「节点小标」开关 {unlock, route, entry}
    const rootRef = useRef(null);

    const load = async () => {
        try {
            // 入口覆盖表跟着节点数据一起取（不另起定时器）；老内核没有这个接口 / 没有 nodes 字段时得到空表，不显示也不报错
            const [r, c, s, en] = await Promise.all([get('/core/proxies'), get('/core/configs').catch(() => null), get('/settings').catch(() => null),
                get('/core/meowx/entries').catch(() => null)]);
            setData(r?.proxies ?? {});
            setEntries(entryIndex(en));
            setRecords(entryRecords(en));
            if (s) {
                setTestSetting(s.test_url ?? '');
            }
            setOverrides({});   // 重新取到的记录里已经有刚测的结果
            setMode(String(c?.mode || '').toLowerCase());
            setError('');
        } catch (err) {
            setError(err.message);
        }
    };
    // 回程 / 解锁：控制服务缓存 10 分钟（主控按需拉），不和节点数据一起等——主控慢时节点照样先出来。
    // 没登录主控 / 老控制服务没有这个接口时什么都不显示；拉取失败时控制服务保留上次的结果，工具栏写一句
    const loadExtras = async () => {
        try {
            const r = await get('/node-extras');
            setExtras({ index: extrasIndex(r), error: r?.logged_in && r.error ? r.error : '' });
        } catch {
            // 留着已有的
        }
    };
    useEffect(() => {
        if (active && running) {
            load();
            loadExtras();
        }
        if (!active) {
            setPop(null);
        }
    }, [active, running, status?.core?.started_at]);
    // 内核刚起来的一两分钟里控制服务在自动测全部节点的延迟（app/latency.go）：隔几秒重取，数字陆续出来
    useEffect(() => {
        const until = (status?.core?.started_at ?? 0) * 1000 + 120000;
        if (!active || !running || Date.now() > until) {
            return;
        }
        const timer = setInterval(() => (Date.now() > until ? clearInterval(timer) : load()), 5000);
        return () => clearInterval(timer);
    }, [active, running, status?.core?.started_at]);
    // 固定的入口被自动回退了：重取覆盖表（图钉换回分叉）
    useEffect(() => {
        if (active && running && status?.entry_pin?.seq) {
            load();
        }
    }, [status?.entry_pin?.seq]);
    // 「换一个入口」：展开那条链上节点所在的组，画出来之后对着它的小标打开气泡
    useEffect(() => {
        if (!active || !entryFocus || !data) {
            return;
        }
        update({ entryFocus: null });
        const target = chainNode(groupsOf(data, mode), entries, entryFocus.chainId, entryFocus.source)
            || chainNode(groupsOf(data, mode), entries, entryFocus.chainId, '');
        if (!target) {
            toast('当前配置里没有用这条转发链的节点', 'warn');
            return;
        }
        if (!show.entry) {
            toast('「节点小标」里关掉了转发链入口，打开后才能在节点上选入口', 'warn');
            return;
        }
        setOpen((o) => ({ ...o, [target.group]: true }));
        setFocus(target);
    }, [active, entryFocus, data]);
    useLayoutEffect(() => {
        if (!focus || !rootRef.current) {
            return;
        }
        setFocus(null);
        const el = rootRef.current.querySelector(`[data-group="${CSS.escape(focus.group)}"] [data-entry-node="${CSS.escape(focus.name)}"]`);
        if (el) {
            el.scrollIntoView({ block: 'center' });
            setPop({ kind: 'entry', name: focus.name, group: focus.group, anchor: el });
        }
    }, [focus]);

    if (!running) {
        return html`<${Card} title="节点">
            <div class="empty">内核没在运行，启动后才能查看与切换节点。<br /><br />
                <${Button} kind="primary" onClick=${() => go('overview')}>去概览启动<//></div>
        <//>`;
    }
    if (error && !data) {
        return html`<${Card} title="节点"><p class="error-text">${stripPeriod(error)}</p><${Button} onClick=${load}>重试<//><//>`;
    }
    if (!data) {
        return html`<${Card} title="节点"><p class="muted">正在载入…</p><//>`;
    }

    const groups = groupsOf(data, mode);
    const setOverride = (name, d) => setOverrides((o) => ({ ...o, [name]: d }));
    const reload = () => {
        load();
    };

    const popInfo = pop?.kind == 'info' && shownExtras(extras.index.get(pop.name), show);
    const popEntry = pop?.kind == 'entry' && show.entry && entries.get(pop.name);
    const changeShow = (next) => {
        setShow(next);
        saveBadgePrefs(next);
    };
    return html`<div class="nodes-page" ref=${rootRef}>
        <div class="toolbar" style="margin-bottom:12px">
            <span class="muted">${groups.length} 个代理组${mode ? ` · 当前${{ rule: '规则', global: '全局', direct: '直连' }[mode] || mode}模式` : ''}${mode == 'direct' ? '（直连模式下不走任何节点）' : ''}${extras.error && html` · <span
                title=${stripPeriod(extras.error)}>回程 / 解锁结论没取到</span>`}</span>
            <span style="flex:1"></span>
            ${testSetting != null && html`<${TestUrlPicker} value=${testSetting} onSaved=${(url) => {
        setTestSetting(url);
        setOverrides({});   // 刚测的结果是旧地址的
    }} />`}
            <${BadgePrefs} show=${show} onChange=${changeShow} pop=${pop} onOpen=${() => setPop(null)} />
            <${Button} small onClick=${() => setOpen(Object.fromEntries(groups.map((g) => [g.name, true])))}>全部展开<//>
            <${Button} small onClick=${() => setOpen({})}>全部收起<//>
            <${Button} small onClick=${() => { load(); loadExtras(); }}>刷新<//>
        </div>
        ${groups.length == 0 && html`<${Card}><div class="empty">配置里没有代理组。</div><//>`}
        ${groups.length > 0 && html`<div class="groups">${groups.map((g) => html`<${Group} key=${g.name} group=${g} proxies=${data}
            testSetting=${testSetting} open=${!!open[g.name]}
            onToggle=${() => setOpen((o) => ({ ...o, [g.name]: !o[g.name] }))} onReload=${reload}
            overrides=${overrides} setOverride=${setOverride} entries=${entries} extras=${extras.index} show=${show} pop=${pop} onPop=${setPop} />`)}</div>`}
        ${popInfo && html`<${ExtraPop} key=${`${pop.kind}|${pop.name}|${pop.inline}`} pop=${pop} info=${popInfo} rootRef=${rootRef}
            onClose=${() => setPop(null)} />`}
        ${canPick(popEntry) && html`<${ExtraPop} key=${`entry|${pop.group}|${pop.name}`} pop=${pop} rootRef=${rootRef} onClose=${() => setPop(null)}>
            <${EntryPick} name=${pop.name} entry=${popEntry} records=${records} reload=${load} />
        <//>`}
    </div>`;
}
