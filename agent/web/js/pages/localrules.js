// 本地规则：「这个域名走直连 / 代理 / 指定代理组 / 拒绝」的列表（规格 miaomiaowuC/Design/local-rules.md，文字照 MeowX 客户端）。
// 可以手动添加、编辑、删除，也可以在「连接」页点一条连接的「选去向」；可以同步到主控（先预览、确认后才写入）。
import { html, useState, useEffect, useRef } from '../lib.js';
import { post } from '../api.js';
import { useStore, toast } from '../store.js';
import { Card, Button, Field, Segmented, Select, Dialog } from '../ui.js';
import { stripPeriod } from '../util.js';
import { matchTitle, actionTitle, destText, destClass, looksLikeIP, loadLocalRules, saveLocalRule, deleteLocalRule } from '../localrules.js';

// 存了之后的提示：内核在跑时规则行变了会让它热重载（不重启），内核不认新配置时运行中的配置不动
function toastSaved(res, text) {
    if (res?.error) {
        toast(`已保存，但应用失败：${stripPeriod(res.error)}。运行中的配置保持不变。`, 'warn');
    } else {
        toast(text);
    }
}

// 新增 / 编辑一条：域名（可直接粘贴网址）+ 匹配方式 + 动作（「代理」再选组）。输入是 IP 时自动按 IP 匹配
function RuleEditor({ rule, view, onClose }) {
    const [input, setInput] = useState(rule?.value ?? '');
    const [suffix, setSuffix] = useState(rule ? rule.match != 'domain' : true);
    const [action, setAction] = useState(rule?.action ?? 'direct');
    const [group, setGroup] = useState(rule?.group ?? '');
    const [error, setError] = useState('');
    const isIP = looksLikeIP(input);
    const groups = view.groups ?? [];
    const save = async () => {
        setError('');
        try {
            const res = await saveLocalRule({
                input, match: suffix ? 'suffix' : 'domain', action, group: action == 'proxy' ? group : '',
                replacing: rule ? { match: rule.match, value: rule.value } : undefined,
            });
            toastSaved(res, '已保存');
            onClose();
        } catch (err) {
            setError(err.message);
        }
    };
    const groupOptions = [['', `跟随主代理组（${view.main_group || '—'}）`], ...groups.map((g) => [g, g])];
    // 这条规则原来指定的组已经不在当前订阅里：照样列出来，免得一打开就被悄悄改掉
    if (group && !groups.includes(group)) {
        groupOptions.push([group, `${group}（不在当前订阅）`]);
    }
    return html`<${Dialog} title=${rule ? '编辑规则' : '添加规则'} onClose=${onClose} actions=${html`
        <${Button} onClick=${onClose}>取消<//>
        <${Button} kind="primary" onClick=${save} disabled=${!input.trim()}>保存<//>`}>
        <input class="input mono" placeholder="域名或 IP，如 example.com" spellcheck="false" autocomplete="off" autocapitalize="off" autofocus
            value=${input} onInput=${(e) => setInput(e.currentTarget.value)}
            onKeyDown=${(e) => { if (e.key == 'Enter' && input.trim()) { e.preventDefault(); save(); } }} />
        <p class="hint">可以直接粘贴网址，会去掉协议头、路径与端口。不支持通配符与网段。</p>
        <div class="section-title">匹配方式</div>
        ${isIP
            ? html`<p class="hint">输入的是 IP，按 IP 匹配</p>`
            : html`<${Segmented} full value=${suffix} onChange=${setSuffix} options=${[[true, matchTitle.suffix], [false, matchTitle.domain]]} />
                <p class="hint">${suffix ? 'example.com 与它的所有子域名（DOMAIN-SUFFIX）' : '只匹配这一个域名（DOMAIN）'}</p>`}
        <div class="section-title">动作</div>
        <${Segmented} full value=${action} onChange=${setAction} options=${['direct', 'proxy', 'reject'].map((a) => [a, actionTitle[a]])} />
        ${action == 'proxy' && html`
            <${Field} label="代理组" wide><${Select} value=${group} onChange=${setGroup} options=${groupOptions} /><//>
            <p class="hint">跟随主代理组：订阅里兜底规则指向的那个组，换订阅后自动跟着变。指定的组不在当前订阅里时这条规则暂不生效。</p>`}
        ${error && html`<p class="error-text">${error}</p>`}
    <//>`;
}

// 「写到哪里」的一行：ok 打勾；muted = 这一处不写、但不是出错（只写模板时的订阅那一行）；否则红叉
function Destination({ ok, muted, title, reason }) {
    const cls = ok ? 'ok-text' : muted ? 'muted' : 'error-text';
    return html`<div class="sync-dest">
        <span class=${'sync-dest__mark ' + cls} aria-hidden="true">${ok ? '✓' : muted ? '–' : '✕'}</span>
        <div>
            <div>${title}</div>
            ${reason && html`<div class=${'item__meta' + (ok || muted ? '' : ' error-text')}>${reason}</div>`}
        </div>
    </div>`;
}

// 「模板」那一行下面的说明
function templateNote(reply) {
    if (reply.template_only) {
        return '规则只写进这个模板：用它的订阅都会带上这些规则';
    }
    const skipped = +reply.template?.skipped || 0;
    return '你是管理员，这份订阅关联了这个模板：用它的订阅都会带上这些规则'
        + (skipped > 0 ? `（${skipped} 条指定的组模板里没有，不写进模板）` : '');
}

// 一条规则在主控那边的结果：规则行，或者为什么跳过
function outcome(item) {
    if (item.status == 'ok') {
        return { text: item.line || item.target || '', ok: true };
    }
    if (item.status == 'missing_group') {
        return { text: `主控那份里没有「${item.group ?? ''}」，跳过`, ok: false };
    }
    return { text: item.reason ? `跳过：${item.reason}` : '主控不接受这条规则，跳过', ok: false };
}

function doneSummary(reply) {
    const c = reply.counts ?? {};
    const parts = [`新增 ${+c.add || 0}`, `更新 ${+c.update || 0}`];
    if (+c.remove > 0) {
        parts.push(`删除 ${+c.remove}`);
    }
    if (+c.skip > 0) {
        parts.push(`跳过 ${+c.skip}`);
    }
    let text = parts.join(' · ');
    if (reply.template_only) {
        text += ` · 写进了模板 ${reply.template?.filename ?? ''}`;
    } else if (reply.template?.write) {
        text += ` · 同时写了模板 ${reply.template?.filename ?? ''}`;
    }
    return text;
}

// 同步到主控：先向主控预览（写到哪里、每条规则落成什么、新增 / 更新几条），确认后才写入。只上传；写到哪里由主控按身份定
function SyncDialog({ view, onClose }) {
    const [phase, setPhase] = useState({ name: 'loading' });
    const [onMissing, setOnMissing] = useState('skip');
    const seq = useRef(0);
    const preview = async (mode) => {
        const mine = ++seq.current;
        setPhase({ name: 'loading' });
        try {
            const res = await post('/local-rules/preview', { on_missing: mode });
            if (mine == seq.current) {
                setPhase({ name: 'ready', res });
            }
        } catch (err) {
            if (mine == seq.current) {
                setPhase({ name: 'failed', message: err.message });
            }
        }
    };
    // 打开时预览一次；「主控那份里没有的组」怎么办改了重新预览
    useEffect(() => { preview(onMissing); }, [onMissing]);
    const confirm = async () => {
        const res = phase.res;
        seq.current++;
        setPhase({ name: 'syncing', res });
        try {
            const done = await post('/local-rules/sync', { on_missing: onMissing, digest: res.digest });
            setPhase({ name: 'done', res: done });
        } catch (err) {
            setPhase({ name: 'failed', message: err.message });
        } finally {
            loadLocalRules().catch(() => { });
        }
    };

    let body, actions = html`<${Button} onClick=${onClose}>取消<//>`;
    if (phase.name == 'loading') {
        body = html`<p class="muted">正在向主控预览…</p>`;
    } else if (phase.name == 'failed') {
        body = html`<p class="error-text">${phase.message}</p>`;
        actions = html`<${Button} onClick=${onClose}>取消<//><${Button} kind="primary" onClick=${() => preview(onMissing)}>重试<//>`;
    } else if (phase.name == 'done') {
        const reply = phase.res.reply ?? {};
        body = html`
            <div class="sync-dest">
                <span class="sync-dest__mark ok-text" aria-hidden="true">✓</span>
                <div><div><b>已同步到主控</b></div><div class="item__meta">${doneSummary(reply)}</div></div>
            </div>
            <p class="hint">主控会更新订阅，在线的客户端稍后自动换上新配置。</p>`;
        actions = html`<${Button} kind="primary" onClick=${onClose}>完成<//>`;
    } else {
        const { res } = phase;
        const reply = res.reply ?? {};
        const counts = reply.counts ?? {};
        const items = reply.rules ?? [];
        const missing = items.filter((it) => it.status == 'missing_group').length;
        const changes = (+counts.add || 0) + (+counts.update || 0) + (+counts.remove || 0);
        const confirmTitle = !res.can_write ? '不能同步'
            : changes == 0 ? '没有要同步的改动'
                : `同步 ${(+counts.add || 0) + (+counts.update || 0)} 条到主控`;
        const syncing = phase.name == 'syncing';
        body = html`
            <div class="section-title">写到哪里</div>
            <${Destination} ok=${!!reply.subscription?.ok} muted=${res.can_write}
                title=${`当前订阅「${reply.subscription?.name || view.sync?.name || ''}」`} reason=${reply.subscription?.reason} />
            ${reply.template?.write
                ? html`<${Destination} ok title=${`模板 ${reply.template.filename ?? ''}`} reason=${templateNote(reply)} />`
                : reply.template?.reason && html`<${Destination} title="模板" reason=${reply.template.reason} />`}

            <div class="section-title">这次同步</div>
            <div class="stats">
                <span>新增 <b>${+counts.add || 0}</b></span>
                <span>更新去向 <b>${+counts.update || 0}</b></span>
                <span>已经一样 <b>${+counts.unchanged || 0}</b></span>
                ${+counts.skip > 0 && html`<span>跳过 <b>${+counts.skip}</b></span>`}
            </div>
            <p class="hint">同步后主控上这组规则共 ${+counts.remote_total || 0} 条（别的设备传的保留）。</p>

            ${(missing > 0 || onMissing == 'main') && html`
                <div class="section-title">指定的组主控那份里没有</div>
                <${Segmented} full value=${onMissing} onChange=${setOnMissing} disabled=${syncing}
                    options=${[['skip', '跳过这些规则'], ['main', `改走主代理组（${reply.main_group || '—'}）`]]} />
                <p class="hint">主控不会替你新建代理组。</p>`}

            <div class="section-title">规则（${items.length}）</div>
            <div class="sync-rules">${items.map((it) => {
                const o = outcome(it);
                return html`<div class="sync-rules__row">
                    <div class="item__mono">${it.value}</div>
                    <div class=${'item__meta' + (o.ok ? ' mono' : ' error-text')}>${o.text}</div>
                </div>`;
            })}</div>
            <p class="hint">写入后主控会更新订阅，在线的客户端（包括这台）稍后自动换上新配置。本机的规则仍然保留。</p>`;
        actions = html`<${Button} onClick=${onClose}>取消<//>
            <${Button} kind="primary" onClick=${confirm} disabled=${syncing || !res.can_sync}>${confirmTitle}<//>`;
    }
    return html`<${Dialog} title="同步到主控" onClose=${onClose} actions=${actions}>${body}<//>`;
}

// 刚删掉的一条已同步的规则：问一句要不要也从主控删
function RemoteRemoveDialog({ rule, onClose }) {
    const remove = async () => {
        try {
            await post('/local-rules/remote-remove', { match: rule.match, value: rule.value });
            toast('已从主控删掉');
        } catch (err) {
            toast(`没能从主控删掉：${stripPeriod(err.message)}`, 'warn');
        }
        onClose();
    };
    return html`<${Dialog} title=${`「${rule.value}」已经同步到主控，也从主控删掉吗？`} onClose=${onClose} actions=${html`
        <${Button} onClick=${onClose}>只删本机<//>
        <${Button} kind="danger" onClick=${remove}>从主控删掉<//>`}>
        <p class="hint">不删的话，订阅里仍会带着这条规则。</p>
    <//>`;
}

export function LocalRules({ active }) {
    const { localRules: view } = useStore();
    const [error, setError] = useState('');
    const [editing, setEditing] = useState(null);   // null = 没在编辑；{ rule } = 编辑这条；{} = 新增
    const [syncing, setSyncing] = useState(false);
    const [removed, setRemoved] = useState(null);   // 刚删掉的一条已同步的规则
    const load = () => loadLocalRules().then(() => setError(''), (err) => setError(err.message));
    // 切到这一页时重新取：订阅换了、别处（连接页）改了规则都跟上
    useEffect(() => {
        if (active) {
            load();
        }
    }, [active]);

    if (!view) {
        return html`<${Card} title="本地规则">${error
            ? html`<p class="error-text">${error}</p><${Button} onClick=${load}>重试<//>`
            : html`<p class="muted">正在载入…</p>`}<//>`;
    }

    const rules = view.rules ?? [];
    const sync = view.sync ?? {};
    const remove = async (rule) => {
        const res = await deleteLocalRule(rule);
        toastSaved(res, '已删除');
        if (res.was_synced) {
            setRemoved(rule);
        }
    };
    // 不能同步（没登录主控、不是这台主控的订阅…）时只写原因，不数未同步、每行也不标同步状态
    const syncLine = !sync.available ? sync.reason
        : rules.length == 0 ? ''
            : sync.unsynced == 0 ? `都已同步到「${sync.name}」` : `${sync.unsynced} 条未同步 · 写进「${sync.name}」`;

    return html`<div>
        <${Card} i=${0}>
            <div class="toolbar">
                <div class="stats" style="flex:1 1 240px">
                    <span><b>${rules.length}</b> 条 · 规则模式下生效</span>
                    ${syncLine && html`<span>${syncLine}</span>`}
                </div>
                <${Button} onClick=${() => setSyncing(true)} disabled=${!sync.available || rules.length == 0}>同步到主控…<//>
                <${Button} kind="primary" onClick=${() => setEditing({})} disabled=${rules.length >= view.max}>添加规则<//>
            </div>
            <p class="hint">只上传：把本机的规则写进当前订阅（管理员在订阅关联了模板时同时写进模板），按域名合并，别的设备传的保留。先预览、确认后才写入。</p>
        <//>

        <${Card} title=${`已添加（${rules.length}）`} i=${1}>
            ${rules.length == 0
                ? html`<div class="empty">尚未添加</div>`
                : html`<div class="list">${rules.map((rule) => html`<div class="item can-wrap" key=${rule.match + ':' + rule.value}>
                    <div class="item__main">
                        <div class="item__mono" title=${rule.value}>${rule.value}</div>
                        <div class="item__meta">${matchTitle[rule.match] || rule.match} · ${sync.available && html`<span
                            class=${'sync-state' + (rule.synced ? ' is-synced' : '')}>${rule.synced ? '已同步' : '未同步'}</span> · `}<span class="mono">${rule.text}</span></div>
                        ${rule.inactive && html`<div class="item__meta error-text">${rule.inactive}</div>`}
                    </div>
                    <span class=${'dest ' + destClass(rule)} title=${rule.target ? `${rule.text},${rule.target}` : rule.inactive}>${destText(rule, view.main_group)}</span>
                    <div class="item__actions">
                        <${Button} small kind="on-card" onClick=${() => setEditing({ rule })}>编辑<//>
                        <${Button} small kind="danger" onClick=${() => remove(rule)}>删除<//>
                    </div>
                </div>`)}</div>`}
            <p class="hint">只在规则模式下生效，排在订阅规则之前（阻止 QUIC 与 po0 直连之后、「混入设置」的自定义规则之前）；从上往下匹配，新加的在最前。「代理」可以跟随订阅的主代理组，也可以指定一个代理组；指定的组不在当前订阅里时这条暂不生效。内核运行中即时生效，已建立的连接不受影响。也可以在「连接」页点一条连接的「选去向」直接设置。</p>
        <//>

        ${editing && html`<${RuleEditor} rule=${editing.rule} view=${view} onClose=${() => setEditing(null)} />`}
        ${syncing && html`<${SyncDialog} view=${view} onClose=${() => setSyncing(false)} />`}
        ${removed && html`<${RemoteRemoveDialog} rule=${removed} onClose=${() => setRemoved(null)} />`}
    </div>`;
}
