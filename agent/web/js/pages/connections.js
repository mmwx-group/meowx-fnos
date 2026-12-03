// 连接：内核当前的连接（2 秒刷新），可关闭单条 / 全部；每行「选去向」= 给这个域名（没有域名的按 IP）建一条本地规则
import { html, useState, useEffect, useRef } from '../lib.js';
import { get, del, seg } from '../api.js';
import { useStore, toast } from '../store.js';
import { Card, Button, Segmented, Dialog } from '../ui.js';
import { formatBytes, formatSpeed, formatDuration, stripPeriod } from '../util.js';
import {
    matchTitle, actionTitle, destText, destClass, proxyGroupText, connTarget, findRule, loadLocalRules, saveLocalRule, deleteLocalRule,
} from '../localrules.js';

function target(m) {
    const host = m.host || m.sniffHost || m.destinationIP || '';
    const port = m.destinationPort ? `:${m.destinationPort}` : '';
    return host.includes(':') && !m.host ? `[${host}]${port}` : host + port;
}

// 「这个域名走：直连 / 代理 ▾ / 拒绝」（同客户端连接详情里的那一组，规格 miaomiaowuC/Design/local-rules.md §2）。
// 「代理」点开是代理组菜单：跟随主代理组，或指定一个组，选一项立刻保存。写进本地规则（与「本地规则」页是同一份），
// 保存后内核按新配置重新启动
function RouteDialog({ target, view, onClose }) {
    const [suffix, setSuffix] = useState(true);
    const [menu, setMenu] = useState(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [mode, setMode] = useState('');
    useEffect(() => {
        get('/core/configs').then((c) => setMode(String(c?.mode || '').toLowerCase()), () => { });
    }, []);

    const mainGroup = view?.main_group || '';
    const groups = view?.groups ?? [];
    const current = findRule(view?.rules, target);
    const match = target.isIP ? 'ip' : suffix ? 'suffix' : 'domain';
    // 当前规则正是这一条（同一个匹配方式与值）时，对应的动作画成选中
    const exact = current && current.match == match && current.value == target.value ? current : null;
    const run = async (fn) => {
        setMenu(false);
        setBusy(true);
        setError('');
        try {
            const res = await fn();
            if (res?.error) {
                setError(`已保存，但应用失败：${stripPeriod(res.error)}。运行中的配置保持不变。`);
            }
        } catch (err) {
            setError(err.message);
        } finally {
            setBusy(false);
        }
    };
    const save = (action, group) => run(() => saveLocalRule({ input: target.value, match, action, group: group || '', to_front: true }));
    const chosen = exact?.action == 'proxy' ? exact.group || '' : null;   // null = 现在不是「代理」

    const otherMode = mode && mode != 'rule' ? ({ global: '全局', direct: '直连' }[mode] || mode) : '';
    const note = error
        || (otherMode && `当前是${otherMode}模式，本地规则不生效（只在规则模式下生效）。`)
        || '只在规则模式下生效，优先于订阅规则。保存后内核按新配置重新启动，现有连接会断开重连。';

    return html`<${Dialog} title=${target.isIP ? '这个 IP 走' : '这个域名走'} onClose=${onClose}
        actions=${html`<${Button} kind="primary" onClick=${onClose}>完成<//>`}>
        <div class="route__value mono" title=${target.value}>${target.value}</div>
        ${!target.isIP && html`<${Segmented} full value=${suffix} onChange=${setSuffix} disabled=${busy}
            options=${[[false, matchTitle.domain], [true, matchTitle.suffix]]} />`}
        <div class="route__actions">
            ${['direct', 'proxy', 'reject'].map((action) => {
                const on = exact?.action == action;
                const pickGroup = action == 'proxy' && groups.length > 0;
                return html`<button type="button" class=${`route__action is-${action}` + (on ? ' is-on' : '')} disabled=${busy} aria-pressed=${on}
                    aria-haspopup=${pickGroup ? 'menu' : undefined} aria-expanded=${pickGroup ? menu : undefined}
                    onClick=${() => (pickGroup ? setMenu(!menu) : save(action))}>
                    <span class="route__title">${actionTitle[action]}${pickGroup && html`<i class="route__caret" aria-hidden="true"></i>`}</span>
                    ${action == 'proxy' && html`<span class="route__sub">${proxyGroupText(on ? exact.group : '', mainGroup)}</span>`}
                </button>`;
            })}
        </div>
        ${menu && html`<div class="menu route__menu" role="menu">
            <button type="button" role="menuitemradio" aria-checked=${chosen === ''} class=${'menu__item' + (chosen === '' ? ' is-current' : '')}
                onClick=${() => save('proxy', '')}>跟随主代理组（${mainGroup || '—'}）</button>
            <div class="menu__group">指定代理组</div>
            ${groups.map((g) => html`<button type="button" role="menuitemradio" aria-checked=${chosen === g}
                class=${'menu__item' + (chosen === g ? ' is-current' : '')} onClick=${() => save('proxy', g)}>${g}</button>`)}
        </div>`}
        <div class="route__current">
            ${current
                ? html`<div class="route__rule">
                        <div class="item__meta">当前规则</div>
                        <div><span class="mono">${current.text}</span> → <b class=${'dest ' + destClass(current)}>${destText(current, mainGroup)}</b></div>
                        ${current.inactive && html`<div class="item__meta error-text">${current.inactive}</div>`}
                    </div>
                    <${Button} small kind="danger" disabled=${busy} onClick=${() => run(() => deleteLocalRule(current))}>删除<//>`
                : html`<div class="item__meta">还没有本地规则，按订阅规则分流</div>`}
        </div>
        <p class=${error || otherMode ? 'error-text' : 'hint'}>${busy ? '正在保存并重新套用…' : note}</p>
    <//>`;
}

export function Connections({ active, go }) {
    const { status, localRules } = useStore();
    const running = !!status?.core?.running;
    const [routing, setRouting] = useState(null);   // 正在「选去向」的目标：{ value, isIP }
    const [data, setData] = useState(null);
    const [error, setError] = useState('');
    const [query, setQuery] = useState('');
    const prev = useRef({ at: 0, bytes: {} });
    const [speed, setSpeed] = useState({});

    const load = async () => {
        try {
            const r = await get('/core/connections');
            // 按两次之间的差算每条的速度
            const now = Date.now();
            const dt = (now - prev.current.at) / 1000;
            const bytes = {}, sp = {};
            for (const c of r?.connections ?? []) {
                bytes[c.id] = [c.download, c.upload];
                const old = prev.current.bytes[c.id];
                if (old && dt > 0 && dt < 10) {
                    sp[c.id] = [Math.max(0, (c.download - old[0]) / dt), Math.max(0, (c.upload - old[1]) / dt)];
                }
            }
            prev.current = { at: now, bytes };
            setSpeed(sp);
            setData(r);
            setError('');
        } catch (err) {
            setError(err.message);
        }
    };
    // 本地规则（每行显示这条连接现在命中的去向）：进页时取一次，改了之后回包里就是新的
    useEffect(() => {
        if (active) {
            loadLocalRules().catch(() => { });
        }
    }, [active]);
    useEffect(() => {
        if (!active || !running) {
            return;
        }
        load();
        const t = setInterval(() => !document.hidden && load(), 2000);
        return () => clearInterval(t);
    }, [active, running]);

    // 「选去向」的弹窗两种画面里都画（带 key，换画面时还是同一个）：保存规则时内核会重启一下，别让弹窗跟着消失
    const dialog = routing && html`<${RouteDialog} key="route" target=${routing} view=${localRules} onClose=${() => setRouting(null)} />`;

    if (!running) {
        return html`<div><${Card} title="连接">
            <div class="empty">内核没在运行。<br /><br /><${Button} kind="primary" onClick=${() => go('overview')}>去概览启动<//></div>
        <//>${dialog}</div>`;
    }

    const close = async (id) => {
        await del(`/core/connections/${seg(id)}`);
        load();
    };
    const closeAll = async () => {
        if (!confirm('关闭全部连接？正在进行的下载、通话等会断开重连。')) {
            return;
        }
        await del('/core/connections');
        toast('已关闭全部连接');
        load();
    };

    const all = (data?.connections ?? []).slice().sort((a, b) => Date.parse(b.start) - Date.parse(a.start));
    const q = query.trim().toLowerCase();
    const list = q ? all.filter((c) => {
        const m = c.metadata || {};
        return [target(m), m.sourceIP, m.process, c.rule, c.rulePayload, ...(c.chains || [])].some((s) => String(s || '').toLowerCase().includes(q));
    }) : all;
    const now = Date.now();

    return html`<div>
        <${Card} i=${0}>
            <div class="toolbar">
                <input class="input" type="search" placeholder="搜索主机、来源 IP、规则、节点" value=${query} onInput=${(e) => setQuery(e.currentTarget.value)} />
                <${Button} kind="danger" onClick=${closeAll} disabled=${all.length == 0}>全部关闭<//>
            </div>
            <div class="stats" style="margin-top:10px">
                <span>连接 <b>${all.length}</b>${q ? ` · 匹配 ${list.length}` : ''}</span>
                <span>累计下载 <b>${formatBytes(data?.downloadTotal ?? 0)}</b></span>
                <span>累计上传 <b>${formatBytes(data?.uploadTotal ?? 0)}</b></span>
            </div>
            ${error && html`<p class="error-text">${stripPeriod(error)}</p>`}
        <//>
        ${!data
            ? html`<p class="muted">正在载入…</p>`
            : list.length == 0
                ? html`<${Card}><div class="empty">${q ? '没有匹配的连接' : '现在没有连接'}</div><//>`
                : html`<div class="list">${list.map((c) => {
                    const m = c.metadata || {};
                    const chain = (c.chains || []).slice().reverse().join(' → ');
                    const rule = c.rule ? (c.rulePayload ? `${c.rule}(${c.rulePayload})` : c.rule) : '';
                    const sp = speed[c.id];
                    const meta = [chain, rule, m.sourceIP && `来自 ${m.sourceIP}`, m.process, formatDuration((now - Date.parse(c.start)) / 1000)].filter(Boolean);
                    const dest = connTarget(m);
                    const local = dest && findRule(localRules?.rules, dest);
                    return html`<div class="conn" key=${c.id}>
                        <div class="conn__main">
                            <div class="conn__host"><span title=${target(m)}>${target(m) || '（未知）'}</span>
                                <span class="badge is-muted">${String(m.network || '').toUpperCase()}</span>
                                ${m.type && html`<span class="badge is-muted">${m.type}</span>`}
                            </div>
                            <div class="conn__meta">${meta.join(' · ')}</div>
                        </div>
                        <div class="conn__traffic">
                            <div>↓ <b>${formatBytes(c.download)}</b>${sp && sp[0] > 0 ? ` · ${formatSpeed(sp[0])}` : ''}</div>
                            <div>↑ <b>${formatBytes(c.upload)}</b>${sp && sp[1] > 0 ? ` · ${formatSpeed(sp[1])}` : ''}</div>
                        </div>
                        <button type="button" class=${'btn small on-card route-btn' + (local ? ' ' + destClass(local) : '')} disabled=${!dest}
                            title=${local ? `本地规则：${local.text} → ${destText(local, localRules?.main_group)}` : '让这个域名走直连、代理（可指定代理组）或拒绝'}
                            onClick=${() => setRouting(dest)}>${local ? destText(local, localRules?.main_group) : '选去向'}</button>
                        <button type="button" class="close-x" title="关闭这条连接" onClick=${() => close(c.id).catch((err) => toast(err.message, 'warn'))}>×</button>
                    </div>`;
                })}</div>`}
        ${dialog}
    </div>`;
}
