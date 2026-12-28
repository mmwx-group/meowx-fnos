// 辅助功能：不属于代理配置本身的小工具。现在只有「加白」一组——po0 加白、GGY 加白（以前在「订阅」页）、AkileCDN 白名单
// （同客户端「辅助功能」，AkileCDN 白名单与 iOS / macOS / meowC / OpenWrt 同一份规格）
import { html, useState, useEffect, useRef } from '../lib.js';
import { post } from '../api.js';
import { useStore } from '../store.js';
import { Card, Button, Switch, Dialog, Segmented } from '../ui.js';
import { stripPeriod, relativeTime, reportTime, same, parsePo0Link, validServiceId } from '../util.js';

// ---------- po0 / GGY 加白：结果、槽位气泡、备注（规格 miaomiaowuC/Design/po0-ggy-results.md，五端同一份） ----------

// 一台 po0 上一次的结果 → { text, cls }（cls：ok-text 绿 / warn-text 黄 / error-text 红）。
// entries 为 null = po0 的应答里没有名单（老版 po0 只回个确认，规格 §1.1「缺字段时信 200」）
function po0ResultText(r) {
    const count = `${(r.entries ?? []).length}` + (r.limit != null ? `/${+r.limit}` : '');
    switch (r.kind) {
    case 'success':
        // 有 limit 才带「条数/limit」；没有名单时只写「已加白」
        return { text: r.limit != null && Array.isArray(r.entries) ? `已加白 · ${count}` : '已加白', cls: 'ok-text' };
    case 'disabled':
        return { text: 'po0 没有开启防火墙', cls: 'warn-text' };
    case 'notApplied':
        return { text: `加白未生效 · ${count}`, cls: 'warn-text' };
    case 'slotConflict':
        return { text: '槽位冲突：本机 IP 已在这台 po0 的其它槽位，先到 po0 面板删除旧槽位', cls: 'error-text' };
    case 'invalidToken':
        return { text: stripPeriod(r.message) || 'token 无效', cls: 'error-text' };   // v2 带原因，v1 没有
    }
    return { text: `失败：${stripPeriod(r.message) || '操作失败'}`, cls: 'error-text' };
}

// po0 的两个接口版本（规格 miaomiaowuC/Design/po0-v2-clients.md）：v1 填上报地址，v2 填 serviceId
const PO0_VERSIONS = [['v1', 'v1'], ['v2', 'v2']];
const PO0_V2_HINT = 'v2 经 Cloudflare 加白，它看到的出口可能和连节点时不同（蜂窝网络常见），加白后仍可能连不上。';

// 列表里这一台的去处：v1 写地址，v2 的主机全都一样、写 serviceId
function po0Endpoint(s, address) {
    return s.version == 'v2' ? `v2 · serviceId ${s.service_id ?? '—'}` : (address || '—');
}

// 选中的版本缺地址 / serviceId / token 所以这台不报（不会悄悄换另一个版本）；不缺时是上一次的结果
function Po0Status({ server }) {
    const missing = { address: '缺上报地址', service_id: '缺 serviceId', token: '缺 token' }[server.missing];
    return missing ? html`<div class="item__meta warn-text">不上报：${missing}</div>` : html`<${ResultLine} r=${server.result} describe=${po0ResultText} />`;
}

// GGY 一个 token 上一次的结果（老内核没有 kind：按 ok / invalid 推）
function ggyResultText(r) {
    const kind = r.kind || (r.ok ? 'success' : (r.invalid ? 'invalidToken' : 'failed'));
    if (kind == 'success') {
        return { text: r.msg ? `已加白 · ${r.msg}` : '已加白', cls: 'ok-text' };
    }
    if (kind == 'invalidToken') {
        return { text: 'token 无效或已失效', cls: 'error-text' };
    }
    return { text: `失败：${stripPeriod(r.error) || '操作失败'}`, cls: 'error-text' };
}

// 结果行：文字 + 上次上报时间；还没报过写「还没上报」
function ResultLine({ r, describe }) {
    if (!r) {
        return html`<div class="item__meta">还没上报</div>`;
    }
    const d = describe(r);
    const when = reportTime(r.at);
    return html`<div class=${'item__meta ' + d.cls} title=${d.text}>${d.text}${when ? ' · ' + when : ''}</div>`;
}

// 同段判断（同 meowx-core 的 po0SameC24）：相等算；任一边以 /24 结尾时前三段相同算；IPv6 只按全等
function sameC24(a, b) {
    a = String(a ?? '').trim();
    b = String(b ?? '').trim();
    if (!a || !b) {
        return false;
    }
    if (a == b) {
        return true;
    }
    if (!a.endsWith('/24') && !b.endsWith('/24')) {
        return false;
    }
    const pa = a.replace(/\/24$/, '').split('.'), pb = b.replace(/\/24$/, '').split('.');
    return pa.length == 4 && pb.length == 4 && pa[0] == pb[0] && pa[1] == pb[1] && pa[2] == pb[2];
}

// 槽位气泡（规格 §2）：锚定在「槽位」按钮上的浮层，点外面 / Esc 关；只读
function Po0Slots({ title, result }) {
    const [open, setOpen] = useState(false);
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
    let body;
    const when = result ? reportTime(result.at) : '';
    if (!result || result.enabled == null) {
        // 没有 200 的结果（没报过 / 失败 / 冲突）：只有那句结果与时间
        const d = result ? po0ResultText(result) : { text: '还没上报', cls: '' };
        body = html`<div class=${'slots__summary ' + d.cls}>${d.text}</div>
            ${when && html`<div class="slots__foot">上次上报 ${when}</div>`}`;
    } else {
        // 应答里没有名单（entries 为 null）就不画名单与空位；没有 current_ip 时 sameC24 不会命中，不标「本机」
        const hasList = Array.isArray(result.entries);
        const entries = result.entries ?? [];
        const limit = hasList && +result.limit > 0 ? +result.limit : 0;
        const empty = Array.from({ length: Math.max(0, limit - entries.length) });
        const summary = !result.enabled ? '防火墙未开启'
            : !hasList ? '防火墙已开启'
                : `防火墙已开启 · 名单 ${entries.length}${limit ? '/' + limit : ' 条'}`;
        body = html`
            <div class="slots__summary">${summary}</div>
            ${(entries.length > 0 || empty.length > 0) && html`<ul class="slots__list">
                ${entries.map((e) => {
                    const mine = sameC24(e.ip, result.current_ip);
                    return html`<li class=${'slots__entry' + (mine ? ' is-mine' : '')}>
                        <span class="slots__ip">${e.ip}</span>
                        ${mine && html`<span class="slots__tag is-mine">本机</span>`}
                        ${e.slot != null && html`<span class="slots__tag">📌 槽位 ${e.slot}</span>`}
                    </li>`;
                })}
                ${empty.map(() => html`<li class="slots__entry is-empty">空位</li>`)}
            </ul>`}
            <div class="slots__foot">
                ${result.current_ip && html`<div>本机出口 ${result.current_ip}</div>`}
                <div>${result.slot != null ? `本机使用槽位 ${result.slot}` : '本机未固定槽位，名单满时最久没上报的会被挤掉'}</div>
                ${when && html`<div>上次上报 ${when}</div>`}
            </div>`;
    }
    return html`<div class="slots">
        <button type="button" class="btn small" aria-label="查看槽位" title="查看槽位" aria-haspopup="dialog" aria-expanded=${open}
            onClick=${(e) => { e.stopPropagation(); setOpen(!open); }}>槽位</button>
        ${open && html`<div class="slots__pop" role="dialog" aria-label=${title} onClick=${(e) => e.stopPropagation()}>
            <div class="slots__title">${title}</div>
            ${body}
        </div>`}
    </div>`;
}

// 改备注的一行（自定义 po0 / GGY token 共用）：输入框 + 保存 / 取消，空 = 清除；最多 40 个字
function NoteEditor({ note, sub, onSave, onCancel }) {
    const [value, setValue] = useState(note ?? '');
    const input = useRef(null);
    useEffect(() => { input.current?.focus(); }, []);
    return html`<div class="item">
        <div class="item__main">
            <div class="item__meta mono">${sub}</div>
            <form class="inline" onSubmit=${(e) => e.preventDefault()}>
                <input ref=${input} class="input" placeholder="备注（可选）" maxlength="40" autocomplete="off" value=${value}
                    onInput=${(e) => setValue(e.currentTarget.value)}
                    onKeyDown=${(e) => {
                        if (e.key == 'Enter') {
                            e.preventDefault();
                            onSave(value.trim());
                        } else if (e.key == 'Escape') {
                            onCancel();
                        }
                    }} />
                <${Button} kind="primary" onClick=${() => onSave(value.trim())}>保存<//>
                <${Button} onClick=${onCancel}>取消<//>
            </form>
        </div>
    </div>`;
}

// 编辑主控登记的一台 po0（规格 miaomiaowuC/Design/po0-panel-override.md §4、po0-v2-clients.md §4）：接口版本、地址（v1）或 serviceId（v2）/
// token（密码框）/ 槽位 /「启用」，每栏下面写主控给的原值（token 脱敏）。切来切去另一种填的值留着，保存时一起交（不合法就不交）；
// 几个框都认整条上报链接，拆开填好。老内核的状态里没有 version：只有 v1。预填当前的有效值；token 留空 = 不改（网页拿不到完整 token），槽位留空 = 不带槽位；与主控相同的值不记成修改（内核里比）。
// 校验不过就地提示、不保存；有本机修改时有「恢复主控配置」。onSubmit(body) 成功时由卡片关掉对话框，失败抛错、在这里显示
function Po0PanelDialog({ server, onSubmit, onClose }) {
    const origin = server.origin ?? {};
    const [version, setVersion] = useState(server.version ?? 'v1');
    const [address, setAddress] = useState(server.host ?? '');
    const [serviceId, setServiceId] = useState(server.service_id != null ? String(server.service_id) : '');
    const [token, setToken] = useState('');
    const [slot, setSlot] = useState(server.slot != null ? String(server.slot) : '');
    const [enabled, setEnabled] = useState(server.enabled !== false);
    const [error, setError] = useState('');
    const [bad, setBad] = useState({});
    const currentToken = String(server.token ?? '').replace(/@[0-9]+$/, '');
    const run = async (body) => {
        setError('');
        try {
            await onSubmit(body);
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
        }
    };
    const input = (value, set) => (e) => {
        const link = parsePo0Link(e.currentTarget.value);
        if (!link) {
            return set(e.currentTarget.value);
        }
        if (link.error || (link.version == 'v2' && !server.version)) {
            set(e.currentTarget.value);
            return setError(link.error || '正在用的内核还不支持 v2');
        }
        e.currentTarget.value = value;   // 拆出来的与现在的相同时不会重画，框里别留着整条链接
        setError('');
        setVersion(link.version);
        if (link.version == 'v2') {
            setServiceId(link.serviceId);
        } else {
            setAddress(link.address);
        }
        setToken(link.token);
        setSlot(link.slot);
    };
    const save = () => {
        const v2 = version == 'v2';
        const a = address.trim(), id = serviceId.trim(), t = token.trim(), n = slot.trim();
        const b = {
            address: !/^[\[\]A-Za-z0-9.:\/_-]{1,255}$/.test(a),
            serviceId: !validServiceId(id),
            token: t != '' && !/^pgnfw_[A-Za-z0-9_-]{4,200}$/.test(t),
            slot: !/^[0-9]{0,2}$/.test(n),
        };
        setBad({ ...b, address: !v2 && b.address, serviceId: v2 && b.serviceId });
        if (v2 && b.serviceId) {
            return setError('serviceId 应为正整数');
        }
        if (!v2 && b.address) {
            return setError(a ? '地址不合法：填 IP 或域名，可带端口' : '请填写 po0 的加白服务器地址');
        }
        if (b.token) {
            return setError(t.includes('@') ? 'token 不带 @槽位，槽位填在「槽位」一栏' : 'token 应为 pgnfw_ 开头的那一整串');
        }
        if (b.slot) {
            return setError('槽位填 0–99 的整数，留空 = 不带槽位');
        }
        return run({
            action: 'panel-set', key: server.key, token: t, slot: n, enabled,
            ...(!b.address && { address: a }),
            ...(server.version && { version, ...(!b.serviceId && { service_id: id }) }),
        });
    };
    const enter = (e) => {
        if (e.key == 'Enter') {
            e.preventDefault();
            save();
        }
    };
    return html`<${Dialog} title=${server.name || po0Endpoint(server, server.host)} onClose=${onClose} actions=${html`
        <${Button} onClick=${onClose}>取消<//>
        <${Button} kind="primary" onClick=${save}>保存<//>`}>
        <p class="hint">只改这台设备上的上报，不回写主控。</p>
        ${server.version && html`<div class="section-title">接口版本</div>
            <${Segmented} value=${version} onChange=${setVersion} options=${PO0_VERSIONS} />
            <p class="hint mono">主控：${origin.version || 'v1'}</p>`}
        ${version == 'v2'
            ? html`<div class="section-title">serviceId</div>
                <input key="serviceId" class=${'input mono' + (bad.serviceId ? ' is-invalid' : '')} placeholder="serviceId，正整数" spellcheck="false" autocomplete="off"
                    autofocus value=${serviceId} onInput=${input(serviceId, setServiceId)} onKeyDown=${enter} />
                <p class="hint mono">主控：${origin.service_id ?? '—'}</p>
                <p class="hint">${PO0_V2_HINT}</p>`
            : html`<div class="section-title">地址</div>
                <input key="address" class=${'input mono' + (bad.address ? ' is-invalid' : '')} placeholder="加白服务器地址：IP 或域名，可带端口" spellcheck="false" autocomplete="off"
                    autocapitalize="off" autofocus value=${address} onInput=${input(address, setAddress)} onKeyDown=${enter} />
                <p class="hint mono">主控：${origin.address || '—'}</p>`}
        <div class="section-title">token</div>
        <input class=${'input mono' + (bad.token ? ' is-invalid' : '')} type="password" autocomplete="new-password"
            placeholder=${currentToken ? `留空 = 不改（当前 ${currentToken}）` : 'token，pgnfw_ 开头'}
            value=${token} onInput=${input(token, setToken)} onKeyDown=${enter} />
        <p class="hint mono">主控：${origin.token || '—'}</p>
        <div class="section-title">槽位</div>
        <input class=${'input mono' + (bad.slot ? ' is-invalid' : '')} inputmode="numeric" maxlength="2" autocomplete="off" placeholder="留空 = 不带槽位"
            value=${slot} onInput=${(e) => setSlot(e.currentTarget.value)} onKeyDown=${enter} />
        <p class="hint mono">主控：${origin.slot != null ? origin.slot : '不带槽位'}</p>
        <label class="po0edit__enable"><${Switch} label="启用" checked=${enabled} onChange=${setEnabled} />启用（上报这台 po0）</label>
        ${error && html`<p class="error-text">${error}</p>`}
        ${server.override && html`<div class="po0edit__reset">
            <${Button} small kind="danger" onClick=${() => run({ action: 'panel-reset', key: server.key })}>恢复主控配置<//>
            <span class="hint">删掉本机修改，回到主控下发的配置</span>
        </div>`}
    <//>`;
}

// po0 加白卡（同客户端「流量控制 → po0 加白」+「自定义 po0 服务器」）：每次操作后用回包原地重画；token 只显示脱敏写法。
// 开着时每台 po0 一行显示上一次上报的结果、「槽位」点开气泡看它的白名单；自己添加的可写备注（有备注时标题是备注）。
// 主控登记的每台可在本机修改（接口版本 / 地址 / serviceId / token / 槽位 / 开关，规格 po0-panel-override.md）：行上有开关与「编辑」，改过的标「已修改」、
// 关掉的整行变灰标「已关闭」；只改本机上报，不回写主控
function Po0Card() {
    const { panel } = useStore();
    const [st, setSt] = useState(null);
    const [error, setError] = useState('');
    const [version, setVersion] = useState('v1');   // 添加表单选的接口版本
    const [address, setAddress] = useState('');
    const [serviceId, setServiceId] = useState('');
    const [token, setToken] = useState('');
    const [note, setNote] = useState('');
    const [bad, setBad] = useState({});
    const [editing, setEditing] = useState(-1);
    const [panelEditing, setPanelEditing] = useState(null);   // 正在编辑的主控登记条目的键
    const busyRef = useRef(false);
    busyRef.current = editing >= 0 || panelEditing != null;
    const alive = useRef(true);
    useEffect(() => () => { alive.current = false; }, []);
    // 用回包重画；打开开关 / 添加 / 改了主控登记的一台（内核回 report_now）之后控制服务在后台补报：
    // 过一会儿再取两次状态，把结果补上（正在编辑时不打断）
    const apply = (res, body) => {
        setSt(res);
        setEditing(-1);
        setPanelEditing(null);
        if (body.action == 'enable' || body.action == 'add' || body.action == 'add-v2' || res?.report_now) {
            for (const delay of [5000, 15000]) {
                setTimeout(() => {
                    if (!alive.current || busyRef.current) {
                        return;
                    }
                    post('/panel/po0', { action: 'status' }).then((r) => {
                        if (alive.current && !busyRef.current) {
                            setSt((cur) => (same(cur, r) ? cur : r));
                        }
                    }, () => { });
                }, delay);
            }
        }
    };
    const act = async (body) => {
        setError('');
        try {
            apply(await post('/panel/po0', body), body);
            return true;
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
            return false;
        }
    };
    // 编辑对话框用：出错抛给对话框就地显示
    const submitPanel = async (body) => apply(await post('/panel/po0', body), body);
    useEffect(() => { act({ action: 'status' }); }, []);
    if (!st) {
        return html`<${Card} title="po0 加白">${error ? html`<p class="error-text">${error}</p>` : html`<p class="muted">正在载入…</p>`}<//>`;
    }
    // 几个框都认整条上报链接：拆开填好，并切到对应的版本
    const input = (value, set) => (e) => {
        const link = parsePo0Link(e.currentTarget.value);
        if (!link || link.error) {
            set(e.currentTarget.value);
            return link && setError(link.error);
        }
        e.currentTarget.value = value;   // 拆出来的与现在的相同时不会重画，框里别留着整条链接
        setError('');
        setVersion(link.version);
        if (link.version == 'v2') {
            setServiceId(link.serviceId);
        } else {
            setAddress(link.address);
        }
        setToken(link.token + (link.slot != '' ? '@' + link.slot : ''));
    };
    const add = async () => {
        const v2 = version == 'v2';
        const a = address.trim(), id = serviceId.trim(), t = token.trim();
        const badToken = !/^pgnfw_[A-Za-z0-9_-]{4,200}(@[0-9]{1,2})?$/.test(t);
        setBad({ address: !v2 && !a, serviceId: v2 && !validServiceId(id), token: badToken });
        if (v2 ? !validServiceId(id) : !a) {
            setError(v2 ? 'serviceId 应为正整数' : '请填写 po0 的加白服务器地址');
            return;
        }
        if (badToken) {
            setError('token 不对：应为 pgnfw_ 开头的那一整串，可带 @槽位');
            return;
        }
        if (await act({ ...(v2 ? { action: 'add-v2', service_id: id } : { action: 'add', address: a }), token: t, note: note.trim() })) {
            setAddress('');
            setServiceId('');
            setToken('');
            setNote('');
        }
    };
    const toggle = html`<${Switch} label="po0 加白" checked=${st.enabled} onChange=${(on) => act({ action: on ? 'enable' : 'disable' })} />`;
    const panelList = st.panel ?? [];
    const custom = st.custom ?? [];
    // 主控列表刷新后那一台不在了：对话框跟着关
    const editingServer = panelEditing != null ? panelList.find((s) => s.key == panelEditing) : null;
    return html`<${Card} title="po0 加白" actions=${toggle}
        desc="把 NAS 的出口 IP 上报到 po0 的加白服务器（主控登记的与自己添加的），内核运行时每 10 分钟自动加白；访问这些 po0 的流量一律直连。">
        ${st.enabled && html`
            <div class="section-title">主控登记（${panelList.length}）</div>
            ${!panel?.logged_in
                ? html`<p class="hint">登录主控账户后自动获取。</p>`
                : panelList.length == 0
                    ? html`<p class="hint">这个账户下没有 po0 服务器。</p>`
                    : html`<div class="list">${panelList.map((s) => {
                        // 本机关掉的：整行变灰、不报，没有结果与槽位；老内核 / 还没重取过列表的老条目没有 key：只能看
                        const off = s.enabled === false;
                        const endpoint = po0Endpoint(s, s.host);
                        return html`<div class=${'item can-wrap' + (off ? ' is-off' : '')}>
                            <div class="item__main">
                                <div class="item__title">
                                    <div class="item__mono">${s.name || endpoint}</div>
                                    ${s.modified && html`<span class="badge">已修改</span>`}
                                    ${off && html`<span class="badge is-muted">已关闭</span>`}
                                </div>
                                ${s.name && html`<div class="item__meta mono">${endpoint}</div>`}
                                ${!off && html`<${Po0Status} server=${s} />`}
                            </div>
                            <div class="item__actions">
                                ${!off && html`<${Po0Slots} title=${s.name || endpoint} result=${s.result} />`}
                                ${s.key && html`
                                    <${Switch} label="启用（上报这台 po0）" checked=${!off}
                                        onChange=${(on) => act({ action: 'panel-set', key: s.key, enabled: on })} />
                                    <${Button} small onClick=${() => { setError(''); setPanelEditing(s.key); }}>编辑<//>`}
                            </div>
                        </div>`;
                    })}</div>`}`}
        <div class="section-title">自定义 po0 服务器（${custom.length}）</div>
        ${custom.length > 0 && html`<div class="list">${custom.map((s, i) => editing == i
            ? html`<${NoteEditor} note=${s.note} sub=${`${po0Endpoint(s, s.address)} · ${s.token}`}
                onSave=${(v) => act({ action: 'note', index: i, note: v })} onCancel=${() => setEditing(-1)} />`
            : html`<div class="item can-wrap">
                <div class="item__main">
                    ${s.note
                        ? html`<div class="item__name">${s.note}</div><div class="item__meta mono">${po0Endpoint(s, s.address)} · ${s.token}</div>`
                        : html`<div class="item__mono">${po0Endpoint(s, s.address)}</div><div class="item__meta mono">${s.token}</div>`}
                    ${st.enabled && html`<${Po0Status} server=${s} />`}
                </div>
                <div class="item__actions">
                    ${st.enabled && html`<${Po0Slots} title=${s.note || po0Endpoint(s, s.address)} result=${s.result} />`}
                    <${Button} small onClick=${() => { setError(''); setEditing(i); }}>备注<//>
                    <${Button} small kind="danger" onClick=${() => act({ action: 'remove', index: i })}>删除<//>
                </div>
            </div>`)}</div>`}
        ${!st.enabled && custom.length > 0 && html`<p class="hint">「po0 加白」关着，这些服务器暂时不上报。</p>`}
        <form class="inline wrap" onSubmit=${(e) => e.preventDefault()}>
            <${Segmented} value=${version} onChange=${setVersion} options=${PO0_VERSIONS} />
            ${version == 'v2'
                ? html`<input key="serviceId" class=${'input is-full' + (bad.serviceId ? ' is-invalid' : '')} placeholder="serviceId，正整数" spellcheck="false" autocomplete="off"
                    value=${serviceId} onInput=${input(serviceId, setServiceId)} />`
                : html`<input key="address" class=${'input is-full' + (bad.address ? ' is-invalid' : '')} placeholder="加白服务器地址：IP 或域名，可带端口" spellcheck="false" autocomplete="off"
                    value=${address} onInput=${input(address, setAddress)} />`}
            <input class=${'input' + (bad.token ? ' is-invalid' : '')} type="password" placeholder="token，pgnfw_ 开头（可带 @槽位）" autocomplete="new-password"
                value=${token} onInput=${input(token, setToken)} />
            <input class="input" placeholder="备注（可选）" maxlength="40" autocomplete="off"
                value=${note} onInput=${(e) => setNote(e.currentTarget.value)} />
            <${Button} kind="primary" onClick=${add}>添加<//>
        </form>
        ${error && html`<p class="error-text">${error}</p>`}
        ${version == 'v2' && html`<p class="hint">${PO0_V2_HINT}</p>`}
        <p class="hint">按 po0 后台给的接口版本选：v1 填地址，v2 填 serviceId；也可以直接粘整条上报链接。</p>
        <p class="hint">地址填 po0 的加白服务器地址（IP 或域名，可带端口，如 1.2.3.4 或 fw.example.com:8443），不一定是节点地址；token 在 po0 后台复制。</p>
        ${editingServer && html`<${Po0PanelDialog} server=${editingServer} onSubmit=${submitPanel} onClose=${() => setPanelEditing(null)} />`}
    <//>`;
}

// GGY 的输入框接受裸 token 或整条分享链接（带 ? 的当链接，取查询串里 token 的值）；合法 = A–Z a–z 0–9 _ -，8–200 位（同 meowx-core）
function parseGgyToken(input) {
    let s = String(input ?? '').trim();
    const q = s.indexOf('?');
    if (q >= 0) {
        s = (new URLSearchParams(s.slice(q + 1).split('#')[0]).get('token') ?? '').trim();
    }
    return /^[A-Za-z0-9_-]{8,200}$/.test(s) ? s : null;
}

// GGY 加白卡（同客户端「GGY 加白」，紧跟 po0 加白卡）：开关 + token 列表（备注 / 脱敏写法 + 上一次的结果）
function GgyCard() {
    const [st, setSt] = useState(null);
    const [error, setError] = useState('');
    const [token, setToken] = useState('');
    const [note, setNote] = useState('');
    const [bad, setBad] = useState(false);
    const [editing, setEditing] = useState(-1);
    const act = async (body) => {
        setError('');
        try {
            setSt(await post('/panel/ggy', body));
            setEditing(-1);
            return true;
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
            return false;
        }
    };
    useEffect(() => { act({ action: 'status' }); }, []);
    if (!st) {
        return html`<${Card} title="GGY 加白">${error ? html`<p class="error-text">${error}</p>` : html`<p class="muted">正在载入…</p>`}<//>`;
    }
    const add = async () => {
        const t = parseGgyToken(token);
        setBad(!t);
        if (!t) {
            setError(token.trim() ? 'token 格式不对' : '请填写 token');
            return;
        }
        if (await act({ action: 'add', token: t, note: note.trim() })) {
            setToken('');
            setNote('');
        }
    };
    const tokens = st.tokens ?? [];
    const toggle = html`<${Switch} label="GGY 加白" checked=${st.enabled} onChange=${(on) => act({ action: on ? 'enable' : 'disable' })} />`;
    return html`<${Card} title="GGY 加白" actions=${toggle}
        desc="把 NAS 的出口 IP 上报到 GGY（咕咕云）服务器的防火墙白名单：填分享链接里的 token（也可以直接粘贴整条链接），每 10 分钟自动加白；上报走直连。">
        <div class="section-title">token（${tokens.length}）</div>
        ${tokens.length > 0 && html`<div class="list">${tokens.map((item, i) => editing == i
            ? html`<${NoteEditor} note=${item.note} sub=${item.token}
                onSave=${(v) => act({ action: 'note', index: i, note: v })} onCancel=${() => setEditing(-1)} />`
            : html`<div class="item can-wrap">
                <div class="item__main">
                    ${item.note
                        ? html`<div class="item__name">${item.note}</div><div class="item__meta mono">${item.token}</div>`
                        : html`<div class="item__mono">${item.token}</div>`}
                    <${ResultLine} r=${item.result} describe=${ggyResultText} />
                </div>
                <div class="item__actions">
                    <${Button} small onClick=${() => { setError(''); setEditing(i); }}>备注<//>
                    <${Button} small kind="danger" onClick=${() => act({ action: 'remove', index: i })}>删除<//>
                </div>
            </div>`)}</div>`}
        ${tokens.some((item) => item.result?.invalid) && html`<p class="hint">有 token 无效或已失效：请到 GGY 重新生成分享链接，添加新的 token 后删掉旧的。</p>`}
        ${!st.enabled && tokens.length > 0 && html`<p class="hint">「GGY 加白」开关关着，添加的 token 暂不上报。</p>`}
        <form class="inline wrap" onSubmit=${(e) => e.preventDefault()}>
            <input class=${'input is-full' + (bad ? ' is-invalid' : '')} type="password" placeholder="token，也可以粘贴整条分享链接" autocomplete="new-password"
                value=${token} onInput=${(e) => setToken(e.currentTarget.value)}
                onKeyDown=${(e) => { if (e.key == 'Enter') { e.preventDefault(); add(); } }} />
            <input class="input" placeholder="备注（可选）" maxlength="40" autocomplete="off"
                value=${note} onInput=${(e) => setNote(e.currentTarget.value)}
                onKeyDown=${(e) => { if (e.key == 'Enter') { e.preventDefault(); add(); } }} />
            <${Button} kind="primary" onClick=${add}>添加<//>
        </form>
        ${error && html`<p class="error-text">${error}</p>`}
    <//>`;
}

// API Key：去掉首尾空白与开头的「X-API-Key:」/「Bearer 」（不分大小写）；合法 = ak_ 开头、后面 8–200 位 A–Z a–z 0–9 _ -（同 meowx-core）
function parseAkileKey(input) {
    let s = String(input ?? '').trim();
    if (/^x-api-key:/i.test(s)) {
        s = s.slice(10).trim();
    } else if (/^bearer /i.test(s)) {
        s = s.slice(7).trim();
    }
    return /^ak_[A-Za-z0-9_-]{8,200}$/.test(s) ? s : null;
}

const akileDesc = '把 NAS 的直连出口 IPv4 写进所选 AkileCDN 规则的入口白名单。控制服务启动、打开开关、添加节点时立刻更新，每 10 分钟检查一次出口 IP、变了才更新。一条规则只能放一个 IP，多台设备都开会互相覆盖。';

// 上一次的结果：已更新为 / 已是（绿）、失败原因（红）、还没更新过（灰）
function AkileResult({ r }) {
    if (!r) {
        return html`<div class="item__meta">还没更新过</div>`;
    }
    const when = +r.at > 0 ? ' · ' + relativeTime(r.at) : '';
    if (r.ok) {
        return html`<div class="item__meta ok-text">${r.kind == 'updated' ? '已更新为' : '已是'} ${r.ip}${when}</div>`;
    }
    return html`<div class="item__meta error-text" title=${r.error || ''}>${r.error || '操作失败'}${when}</div>`;
}

// 「从订阅添加节点」：选节点（带搜索）→ 同一端口有多条规则时选规则
function AkilePicker({ added, onClose, onAdded }) {
    const [nodes, setNodes] = useState(null);
    const [query, setQuery] = useState('');
    const [rules, setRules] = useState(null);   // { node, list }
    const [error, setError] = useState('');
    useEffect(() => {
        post('/panel/akile', { action: 'nodes' }).then((res) => setNodes(res.nodes ?? []), (err) => {
            setNodes([]);
            setError(stripPeriod(err.message) || '操作失败');
        });
    }, []);
    const add = async (node, rule) => {
        setError('');
        try {
            onAdded(await post('/panel/akile', { action: 'add', rule_id: rule.id, port: node.port, name: node.name, label: rule.summary ?? '' }));
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
        }
    };
    // 点了一个节点：按它的端口查规则，0 条报原因、1 条直接加、多条让用户选
    const pick = async (node) => {
        setError('');
        let res;
        try {
            res = await post('/panel/akile', { action: 'rules', port: node.port });
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
            return;
        }
        const list = res.rules ?? [];
        if (list.length == 0) {
            setError(`没有监听端口 ${node.port} 的规则：确认这个节点是 AkileCDN 的转发、API Key 属于这条规则的账号`);
        } else if (list.length == 1) {
            await add(node, list[0]);
        } else {
            setRules({ node, list });
        }
    };
    let body;
    if (rules) {
        body = html`
            <p class="hint">${rules.node.name} · ${rules.node.server}:${rules.node.port}</p>
            <div class="list akile-options">${rules.list.map((rule) => {
                const done = added.includes(rule.id);
                const parts = [`规则 #${rule.id}`];
                if (rule.summary) {
                    parts.push(rule.summary);
                }
                if (rule.node_id) {
                    parts.push(`节点 ${rule.node_id}`);
                }
                parts.push(`当前白名单 ${rule.entry_whitelist || '未设置'}`);
                return html`<div class="item">
                    <div class="item__main">
                        <div class="item__name akile-wrap">${parts.join(' · ')}</div>
                        ${done && html`<div class="item__meta">这条规则已经添加过</div>`}
                    </div>
                    <${Button} small kind="primary" disabled=${done} onClick=${() => add(rules.node, rule)}>选这条<//>
                </div>`;
            })}</div>`;
    } else if (!nodes) {
        body = html`<p class="muted">正在载入…</p>`;
    } else if (nodes.length == 0) {
        body = !error && html`<div class="empty">当前订阅里没有可选的节点</div>`;
    } else {
        const q = query.trim().toLowerCase();
        const shown = nodes.filter((n) => !q || String(n.name).toLowerCase().includes(q) || `${n.server}:${n.port}`.toLowerCase().includes(q));
        body = html`
            <input class="input" type="search" placeholder="搜索节点" spellcheck="false" autocomplete="off" autofocus
                value=${query} onInput=${(e) => setQuery(e.currentTarget.value)} />
            <div class="list akile-options">${shown.length == 0
                ? html`<div class="empty">没有匹配的节点</div>`
                : shown.map((n) => html`<div class="item">
                    <div class="item__main">
                        <div class="item__name">${n.name}</div>
                        <div class="item__meta mono">${n.server}:${n.port}${n.type ? ' · ' + n.type : ''}</div>
                    </div>
                    <${Button} small kind="primary" onClick=${() => pick(n)}>选择<//>
                </div>`)}</div>`;
    }
    return html`<${Dialog} title=${rules ? '选择要加白的规则' : '从当前订阅里选择节点'} onClose=${onClose} actions=${html`
        ${rules && html`<${Button} onClick=${() => setRules(null)}>返回<//>`}
        <${Button} onClick=${onClose}>取消<//>`}>
        ${body}
        ${error && html`<p class="error-text">${error}</p>`}
    <//>`;
}

// AkileCDN 白名单卡（同客户端「AkileCDN 白名单」+「AkileCDN 节点」子页）：开关、API Key（只显示脱敏写法，完整值只在输入框里）、
// 节点列表与每个节点上一次的结果、「从订阅添加节点」。打开开关、换 Key、开着时添加当场写一次，回包里带着结果；
// 页面开着、开关开着时每 3 秒刷新一次结果
function MkcloudCard({ active }) {
    const [state, setState] = useState({ products: [] });
    const [error, setError] = useState('');
    const [id, setId] = useState('');
    const [key, setKey] = useState('');
    const [busy, setBusy] = useState(false);
    const act = async (action, params = {}) => {
        if (busy) return;
        setError('');
        setBusy(true);
        try {
            const res = await post('/panel/mkcloud', { action, ...params });
            setState(res);
            if (action === 'set') {
                setKey('');
                setId('');
            }
        } catch (_) {
            setError('操作失败，请检查产品编号和密钥，确认内核支持 Mkcloud。');
        } finally {
            setBusy(false);
        }
    };
    useEffect(() => { if (active) act('status'); }, [active]);
    const save = () => {
        let hosting_id = id.trim();
        if (!/^[1-9][0-9]{0,17}$/.test(hosting_id)) {
            try {
                const u = new URL(hosting_id, 'https://www.mkcloud.net/');
                if (u.origin === 'https://www.mkcloud.net' && u.pathname === '/index.php' &&
                        u.searchParams.get('m') === 'provincewhitelist') hosting_id = u.searchParams.get('hosting_id');
            } catch (_) { /* validated below */ }
        }
        if (!/^[1-9][0-9]{0,17}$/.test(hosting_id) || !/^pwl_[a-zA-Z0-9_-]{8,256}$/.test(key.trim())) {
            setError('请填写有效的 hosting_id 和 pwl_ 开头的 API Key。');
            return;
        }
        return act('set', { hosting_id, key: key.trim() });
    };
    const toggle = html`<${Switch} label="自动加白" checked=${state.enabled}
        onChange=${(on) => act(on ? 'enable' : 'disable')} />`;
    return html`<${Card} title="Mkcloud IP 白名单" actions=${state.products?.length ? toggle : null}
        desc="开启后，内核运行时每 10 分钟检查直连公网 IPv4，变化时自动添加。添加会切换为 IP 模式，满额时移除最早的规则（含手动添加的网段）。">
        ${error && html`<p class="error-text">${error}</p>`}
        <div class="list">${(state.products ?? []).map((p) => html`<div class="item">
          <div class="item__body"><div class="item__name">产品 #${p.hosting_id}</div>
            <div class="hint">${p.error || (p.ip ? '已添加 ' + p.ip + (p.removed_ip ? '，已移除 ' + p.removed_ip : '') : '尚未上报')}</div></div>
          <${Button} onClick=${() => act('remove', { hosting_id: p.hosting_id })}>从本机移除<//></div>`)}</div>
        <form class="inline" onSubmit=${(e) => e.preventDefault()}>
          <input class="input" placeholder="hosting_id 或产品 API 地址" value=${id} onInput=${(e) => setId(e.currentTarget.value)} />
          <input class="input" type="password" autocomplete="new-password" placeholder="API Key（pwl_…）" value=${key} onInput=${(e) => setKey(e.currentTarget.value)} />
          <${Button} kind="primary" disabled=${busy} onClick=${save}>保存到本机<//>
          ${state.enabled && html`<${Button} disabled=${busy} onClick=${() => act('report')}>立即加白<//>`}
        </form>
    <//>`;
}

function AkileCard({ active }) {
    const [st, setSt] = useState(null);
    const [error, setError] = useState('');
    const [key, setKey] = useState('');
    const [badKey, setBadKey] = useState(false);
    const [changing, setChanging] = useState(false);
    const [picking, setPicking] = useState(false);
    const working = useRef(0);
    const act = async (body) => {
        setError('');
        working.current++;
        try {
            const res = await post('/panel/akile', body);
            setSt(res);
            return res;
        } catch (err) {
            setError(stripPeriod(err.message) || '操作失败');
            throw null;   // 已经显示在卡片里，按钮不再弹提示
        } finally {
            working.current--;
        }
    };
    useEffect(() => { act({ action: 'status' }).catch(() => { }); }, []);
    const polling = !!(active && st?.enabled && st?.nodes?.length);
    useEffect(() => {
        if (!polling) {
            return;
        }
        const t = setInterval(() => {
            if (document.hidden || working.current > 0) {
                return;
            }
            post('/panel/akile', { action: 'status' }).then((res) => {
                if (working.current == 0) {
                    setSt((cur) => (same(cur, res) ? cur : res));
                }
            }, () => { });
        }, 3000);
        return () => clearInterval(t);
    }, [polling]);
    if (!st) {
        return html`<${Card} title="AkileCDN 白名单">${error ? html`<p class="error-text">${error}</p>` : html`<p class="muted">正在载入…</p>`}<//>`;
    }
    const saveKey = async () => {
        const k = parseAkileKey(key);
        setBadKey(!k);
        if (!k) {
            setError(key.trim() ? 'API Key 应以 ak_ 开头' : '先填写 API Key');
            return;
        }
        await act({ action: 'setkey', key: k });
        setKey('');
        setChanging(false);
    };
    const nodes = st.nodes ?? [];
    const max = +st.max || 20;
    const blocked = !st.has_key ? '先填写 API Key' : nodes.length >= max ? `最多 ${max} 个节点` : '';
    const toggle = html`<${Switch} label="AkileCDN 白名单" checked=${st.enabled} onChange=${(on) => act({ action: on ? 'enable' : 'disable' }).catch(() => { })} />`;
    return html`<${Card} title="AkileCDN 白名单" actions=${toggle} desc=${akileDesc}>
        <div class="section-title">API Key</div>
        ${st.has_key && !changing
            ? html`<div class="list"><div class="item">
                <div class="item__main"><div class="item__mono">${st.key}</div></div>
                <div class="item__actions">
                    <${Button} small onClick=${() => { setChanging(true); setError(''); }}>更换<//>
                    <${Button} small kind="danger" onClick=${() => act({ action: 'clearkey' })}>删除<//>
                </div>
            </div></div>`
            : html`<form class="inline" onSubmit=${(e) => e.preventDefault()}>
                <input class=${'input' + (badKey ? ' is-invalid' : '')} type="password" placeholder="API Key，ak_ 开头" autocomplete="new-password"
                    value=${key} onInput=${(e) => setKey(e.currentTarget.value)}
                    onKeyDown=${(e) => { if (e.key == 'Enter') { e.preventDefault(); e.currentTarget.nextElementSibling?.click(); } }} />
                <${Button} kind="primary" onClick=${saveKey}>保存<//>
                ${changing && html`<${Button} onClick=${() => { setChanging(false); setKey(''); setBadKey(false); setError(''); }}>取消<//>`}
            </form>
            <p class="hint">在 AkileCDN 后台「开放接口」里创建 API Key（ak_ 开头）。Key 等同账号权限，只保存在本机。</p>`}
        <div class="section-title">AkileCDN 节点（${nodes.length}）</div>
        ${nodes.length > 0 && html`<div class="list">${nodes.map((n, i) => html`<div class="item">
            <div class="item__main">
                <div class="item__name">${n.name}</div>
                <div class="item__meta">${[`规则 #${n.rule_id}`].concat(n.label ? [n.label] : [], [`端口 ${n.port}`]).join(' · ')}</div>
                <${AkileResult} r=${n.result} />
            </div>
            <${Button} small kind="danger" onClick=${() => act({ action: 'remove', index: i })}>删除<//>
        </div>`)}</div>`}
        <div class="inline akile-add">
            <${Button} kind="primary" disabled=${!!blocked} onClick=${() => { setError(''); setPicking(true); }}>从订阅添加节点<//>
            ${blocked && html`<span class="hint">${blocked}</span>`}
        </div>
        ${error && html`<p class="error-text">${error}</p>`}
        ${!st.enabled && html`<p class="hint">「AkileCDN 白名单」开关关着，添加的节点暂不更新。</p>`}
        ${picking && html`<${AkilePicker} added=${nodes.map((n) => n.rule_id)} onClose=${() => setPicking(false)}
            onAdded=${(res) => { setSt(res); setPicking(false); }} />`}
    <//>`;
}

// 「加白」组标题：说明收进标题旁的 ⓘ（点开 / 收起）
function WhitelistHead() {
    const [open, setOpen] = useState(false);
    return html`<div class="group enter" style="--i:0">
        <div class="group__head">
            <h2 class="group__title">加白</h2>
            <button type="button" class=${'group__info' + (open ? ' is-open' : '')} aria-label="关于加白" aria-expanded=${open}
                onClick=${() => setOpen(!open)}>ⓘ</button>
        </div>
        ${open && html`<p class="group__tip">把 NAS 的直连出口 IP 告诉节点那一端的防火墙：po0、GGY 服务器把发起请求的 IP 加白，AkileCDN 把它写进规则的入口白名单。
            内核运行时每 10 分钟上报一次（AkileCDN 只在出口 IP 变了时才写，控制服务启动后的第一轮一定写）；上报一律直连，不经代理。</p>`}
    </div>`;
}

export function Extras({ active }) {
    return html`<div>
        <${WhitelistHead} />
        <div class="grid-2">
            <div><${Po0Card} /><${GgyCard} /></div>
            <div><${AkileCard} active=${active} /></div>
            <div><${MkcloudCard} active=${active} /></div>
        </div>
    </div>`;
}
