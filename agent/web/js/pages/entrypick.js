// 管理员自选转发链入口（规格 miaomiaowuC/Design/entry-pick.md §3）：节点页入口小标点开的选择列表、节点上的图钉小标、
// 固定的入口被自动回退时的提醒。纯函数（文字、延迟显示）在 ../entries.js。
// 内核接口经控制服务的 /api/core/ 原样转：PUT / DELETE /meowx/entries/pin、POST /meowx/entries/probe。
import { html, useState, useEffect } from '../lib.js';
import { post, put, del } from '../api.js';
import { useStore, update, toast } from '../store.js';
import { Button, Dialog } from '../ui.js';
import { stripPeriod } from '../util.js';
import { chainRecords, pinnedIp, nameOf, pickSubtitle, followSubtitle, pickFootnote, pickRows, probeMap, releaseText } from '../entries.js';

// 分叉小图标：主控给这个节点指定了入口（入口覆盖）
export const EntryIcon = ({ size = 14 }) => html`<svg viewBox="0 0 16 16" width=${size} height=${size} aria-hidden="true" fill="none" stroke="currentColor"
    stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
    <path d="M8 14V9.5M8 9.5C8 6.5 4 7 4 3M8 9.5C8 6.5 12 7 12 3M2.2 4.8 4 3l1.8 1.8M10.2 4.8 12 3l1.8 1.8" /></svg>`;

// 图钉：这台 NAS 固定了这条链的某个入口（同一条链上的节点都换成它）
export const PinIcon = ({ size = 14 }) => html`<svg viewBox="0 0 24 24" width=${size} height=${size} aria-hidden="true" fill="none" stroke="currentColor"
    stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5" /><path d="M9 3h6l-1 6 3 4H7l3-4z" /></svg>`;

const InfoIcon = () => html`<svg viewBox="0 0 24 24" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor"
    stroke-width="2.2" stroke-linecap="round"><circle cx="12" cy="12" r="9" /><path d="M12 8h.01M11 12h1v5h1" /></svg>`;

// 内核接口的链参数：多个主控同 chainId 时靠 source 分
const chainBody = (entry) => ({ chainId: entry.chainId, ...(entry.source ? { source: entry.source } : {}) });

// 气泡内容（外框与摆放用节点页的 .xpop）。打开时测一次本机延迟（内核同时向主控现拉到出口延迟，整次约 5 秒内），
// 测完重取一次覆盖表（内核按拉到的状态补上了候选的健康状况）
export function EntryPick({ name, entry, records, reload }) {
    const [probe, setProbe] = useState(null);   // IP → 毫秒 | null（超时）；null = 还没测过
    const [measuring, setMeasuring] = useState(false);
    const [busy, setBusy] = useState(false);
    const chain = chainRecords(records, entry);
    const pinned = pinnedIp(entry);

    const measure = async () => {
        setMeasuring(true);
        try {
            setProbe(probeMap(await post('/core/meowx/entries/probe', chainBody(entry))));
            await reload();
        } catch (err) {
            setProbe(new Map());
            toast(`测本机延迟失败：${stripPeriod(err.message)}`, 'warn');
        } finally {
            setMeasuring(false);
        }
    };
    useEffect(() => {
        measure();
    }, [entry.chainId, entry.source]);

    // 固定到一个入口 / 恢复跟随主控；只对新连接生效（内核不关已有连接）
    const act = async (fn) => {
        if (busy) {
            return;
        }
        setBusy(true);
        try {
            await fn();
        } catch (err) {
            toast(stripPeriod(err.message), 'warn');
        } finally {
            await reload();
            setBusy(false);
        }
    };
    const pick = (ip) => ip != pinned && act(() => put('/core/meowx/entries/pin', { ...chainBody(entry), ip }));
    const follow = () => pinned && act(() => {
        const q = new URLSearchParams({ chainId: String(entry.chainId) });
        if (entry.source) {
            q.set('source', entry.source);
        }
        return del('/core/meowx/entries/pin?' + q);
    });

    const rows = pickRows(entry, chain, probe, measuring);
    const pinnedName = pinned ? nameOf(entry, pinned) || pinned : '';
    return html`
        <div class="xpop__head">
            <span class="epick__icon">${pinned ? html`<${PinIcon} size=${16} />` : html`<${EntryIcon} size=${16} />`}</span>
            <span class="xpop__name" title=${name}>${name}</span>
            <span class="epick__admin">管理员</span>
        </div>
        <div class="epick__sub">${pickSubtitle(entry)}</div>
        <div class="epick__list" role="radiogroup" aria-label="转发链入口">
            <button type="button" role="radio" aria-checked=${!pinned} class=${'epick__row' + (!pinned ? ' is-on' : '')}
                disabled=${busy} onClick=${follow}>
                <span class="epick__radio"></span>
                <span class="epick__main">
                    <span class="epick__name">跟随主控</span>
                    <span class="epick__desc">${followSubtitle(entry, chain)}</span>
                </span>
            </button>
            ${rows.map((r) => html`<button key=${r.ip} type="button" role="radio" aria-checked=${r.selected}
                class=${'epick__row' + (r.selected ? ' is-on' : '') + (r.healthy ? '' : ' is-down')}
                disabled=${!r.healthy || busy} onClick=${() => pick(r.ip)}>
                <span class="epick__radio"></span>
                <span class="epick__main">
                    <span class="epick__line"><span class="epick__name">${r.label}</span>${r.inUse && html`<span class="epick__inuse">主控在用</span>`}</span>
                    ${r.label != r.ip && html`<span class="epick__ip">${r.ip}</span>`}
                </span>
                <span class=${'epick__lat is-' + r.latency.tier} title=${r.latency.split}>
                    <span class="epick__total">${r.latency.total}</span>
                    <span class="epick__split">${r.latency.split}</span>
                </span>
            </button>`)}
        </div>
        <div class="epick__note"><${InfoIcon} /><span>${pickFootnote(pinnedName)}</span></div>
        <div class="epick__actions">
            <${Button} small onClick=${measure} disabled=${measuring}>${measuring ? '测量中…' : '重测本机延迟'}<//>
            ${pinned && html`<${Button} small kind="soft" onClick=${follow} disabled=${busy}>恢复跟随主控<//>`}
        </div>`;
}

// 自动回退的提醒：内核经 hook 告诉控制服务（kind = entry_pin_released），经 /api/status 的 entry_pin 交来（带递增序号）。
// 只提醒这个网页打开之后才发生的；「换一个入口」去节点页打开那条链的气泡
let seenSeq = null;

export function EntryPinAlert({ go }) {
    const { status } = useStore();
    const [shown, setShown] = useState(null);
    const notice = status?.entry_pin;
    const seq = status ? +(notice?.seq || 0) : null;
    useEffect(() => {
        if (seq == null) {
            return;
        }
        if (seenSeq == null) {
            seenSeq = seq;   // 打开网页之前的那些不提醒
            return;
        }
        if (seq > seenSeq) {
            seenSeq = seq;
            setShown(notice);
        }
    }, [seq]);
    if (!shown) {
        return null;
    }
    const t = releaseText(shown);
    const close = () => setShown(null);
    const another = () => {
        update({ entryFocus: { chainId: shown.chainId, source: shown.panel || '', at: Date.now() } });
        close();
        go('nodes');
    };
    return html`<${Dialog} title=${t.title} onClose=${close} actions=${html`
        <${Button} onClick=${another}>换一个入口<//>
        <${Button} kind="primary" onClick=${close}>知道了<//>`}>
        <p class="hint">${t.body}</p>
    <//>`;
}
