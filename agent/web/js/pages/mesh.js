// 喵窝：NAS 用官方 tailscale 加入主控的喵窝（同 OpenWrt 版「喵窝」页），把局域网开放给同一管理员账号的其它设备。
// 开关 /「保存并应用」把设置交给控制服务入网（最多一两分钟，按钮转圈等它）；页面开着时每 5 秒取一次状态。
// 主控那边的信息（访问范围、设备上限、同网络的设备 / 站点、可经喵窝连接的服务器）与「白名单节点经喵窝连线」开关在 MeshPanel：
// 要向主控发请求，只在打开页面、应用完时取一次，不进 5 秒一次的轮询。
// 设备中继（规格 miaomiaowuC/Design/mesh-peer-relay.md §2.4 / §5.3，同 OpenWrt 版）：主控 status 带 device_relay.enabled 时
// 显示 RelayCard（开关 / 端口 / 静态地址 / DDNS / 共享范围、状态、NAT 与端口映射提示、正在经本机中继的会话）；页面看得见时
// 每 15 秒取一次主控汇总的路径（GET /mesh/paths，顺手让控制服务在后台对账一次），「其它设备」按它显示经哪台中继
import { html, useState, useEffect, useRef } from '../lib.js';
import { get, put, post } from '../api.js';
import { useStore, toast, refreshPanel } from '../store.js';
import { Card, Field, Switch, Button, Dialog, TextInput, NumberInput, Select } from '../ui.js';
import { same, stripPeriod, formatBytes } from '../util.js';

// peer_relay 的「ip:port:vni:N」（或 ip:port:N）→ ip:port
const relayAddr = (v) => String(v ?? '').replace(/(:vni)?:[0-9]+$/, '');
// 设备名的短名（去掉 MagicDNS 后缀）
const shortName = (v) => String(v ?? '').replace(/\.$/, '').split('.')[0];

// 「ip:port」/「[ip]:port」→ { ip, port }
function splitAddr(a) {
    const m = String(a ?? '').match(/^\[([^\]]+)\]:(\d+)$/) || String(a ?? '').match(/^([^:]+):(\d+)$/);
    return m ? { ip: m[1].toLowerCase(), port: +m[2] } : null;
}

// 本机当中继时会话一端的外网地址 → 设备名：地址与端口都对上设备上报的端点的那台，否则 IP 只对上一台的那台；
// 同一公网 IP 后面不止一台又分不出时不认（显示地址）
function endpointName(endpoint, peers) {
    const e = splitAddr(endpoint);
    if (!e) {
        return null;
    }
    const hits = (port) => peers.filter((p) => (p.addrs ?? []).some((a) => {
        const x = splitAddr(a);
        return x?.ip == e.ip && (!port || x.port == e.port);
    }));
    const exact = hits(true);
    if (exact.length == 1) {
        return shortName(exact[0].name || exact[0].dns_name);
    }
    const byIp = hits(false);
    return byIp.length == 1 ? shortName(byIp[0].name || byIp[0].dns_name) : null;
}

const linksOf = (paths) => (paths?.paths?.success !== false ? paths?.paths?.links ?? [] : []);

// 一条主控记录的路径文字：direct / peer_relay / derp，没有记录不显示
function linkPathText(l) {
    if (l?.path == 'direct') {
        return '直连';
    }
    if (l?.path == 'peer_relay') {
        return l.via?.name ? `经 ${l.via.name} 中继${l.via.owner == 'other' ? '（他人的）' : ''}` : '经设备中继';
    }
    if (l?.path == 'derp') {
        return `经中继服务器 ${l.derp?.name || l.derp?.region_code || ''}`;
    }
    return '';
}

// 本机看到的对端路径（类型以本机实时值为准）：中继设备名先用本机认出的（agent 的 peer_relay_via：中继 IP 对上某台设备
// 上报的公网端点），再用主控 links 的 via.name，都没有只写「经设备中继」（不带 IP）；中继服务器名从主控补，没有就写区域代码。
// 本机判不出（PeerRelay 为空、没流量）时写「空闲」，不拿主控的旧记录顶上
function peerPathText(p, paths) {
    if (!p.online) {
        return '离线';
    }
    const links = linksOf(paths);
    if (p.peer_relay) {
        if (p.peer_relay_via) {
            return `经 ${shortName(p.peer_relay_via)} 中继`;
        }
        const addr = relayAddr(p.peer_relay);
        const l = links.find((x) => x.path == 'peer_relay' && x.via_addr == addr) ?? links.find((x) => p.ip && x.b?.ip == p.ip && x.path == 'peer_relay');
        return l?.via?.name ? linkPathText(l) : '经设备中继';
    }
    if (p.direct) {
        return '直连';
    }
    if (!p.active) {
        return '空闲';
    }
    if (p.relay) {
        const l = links.find((x) => x.path == 'derp' && x.derp?.region_code == p.relay);
        return `经中继服务器 ${l?.derp?.name || p.relay}`;
    }
    return '';
}

function agoText(ts) {
    const t = Date.parse(ts ?? '');
    return t ? `${Math.max(0, Math.round((Date.now() - t) / 60000))} 分钟前` : '';
}

const relayStates = { disabled: '已关闭', pending: '等待本机按新设置开启…', active: '中继中', version_too_old: 'tailscale 版本太旧', error: '出错', offline: '离线' };

// 设备中继一节。paths = GET /mesh/paths（父组件 15 秒一刷）；dr = 主控 status 的 device_relay
function RelayCard({ dr, paths, peers = [] }) {
    const [info, setInfo] = useState(null);     // GET /mesh/relay
    const [form, setForm] = useState(null);
    const [net, setNet] = useState(undefined);  // netcheck：undefined = 还没查，null = 在查
    const [busy, setBusy] = useState(false);
    const load = async () => {
        try {
            const r = await get('/mesh/relay');
            setInfo(r);
            const c = r.relay ?? {};
            setForm({ enabled: !!c.enabled, port: c.port || 40000, eps: (c.static_endpoints ?? []).join(', '), ddns: c.ddns_host ?? '', share: c.share == 'all' ? 'all' : 'self' });
            // NAT 情况：中继开着时打开页面查一次（有网络开销，不进轮询）
            if (c.enabled && net === undefined) {
                setNet(null);
                get('/mesh/netcheck').then(setNet, () => setNet({ success: false }));
            }
        } catch (err) {
            setInfo({ success: false, error: err.message });
        }
    };
    useEffect(() => { load(); }, []);
    if (!info || !form) {
        return html`<${Card} title="设备中继" i=${2}><p class="muted">正在载入…</p><//>`;
    }
    if (info.success === false) {
        return html`<${Card} title="设备中继" i=${2}><p class="hint">${stripPeriod(info.error || '没能读到中继设置')}</p><${Button} small onClick=${load}>重试<//><//>`;
    }
    const r = info.relay ?? {};
    const last = paths?.last ?? info.last;
    const unsupported = last?.relay_supported === false || info.local?.supported === false;
    const save = async () => {
        setBusy(true);
        try {
            const res = await put('/mesh/relay', {
                enabled: form.enabled, port: +form.port || 40000,
                static_endpoints: form.eps.split(/[\s,，]+/).map((x) => x.trim()).filter(Boolean),
                ddns_host: form.ddns.trim(), share: dr.can_share ? form.share : (r.share || 'self'),
            });
            if (res?.error) {
                toast(`中继设置没保存成功：${stripPeriod(res.error)}`, 'warn');
            } else {
                toast(form.enabled ? '已保存，正在按新设置开启中继' : '已关闭设备中继');
                setTimeout(load, 8000);   // 控制服务在后台对账（tailscale set + 补报），几秒后再取一次
            }
        } catch (err) {
            toast(`中继设置没保存成功：${stripPeriod(err.message)}`, 'warn');
        } finally {
            setBusy(false);
            load();
        }
    };
    // 状态以本机上次上报拿到的为准（3 分钟内），否则用主控的
    const fresh = last?.state && last.at && Date.now() / 1000 - last.at < 180;
    const state = fresh ? last.state : (r.state || (r.enabled ? 'pending' : 'disabled'));
    const message = fresh ? last.message : r.message;
    const relays = paths?.paths?.relays ?? [];
    const mine = relays.find((x) => String(x.device_id) == String(info.device_id));
    const sessions = mine?.sessions ?? [];
    const local = paths?.local ?? null;
    const end = (x) => (x?.type == 'other' ? '其他用户' : x?.name || '?');
    const port = +form.port || r.port || 40000;
    return html`<${Card} title="设备中继" i=${2} desc="两台喵窝设备打洞失败时，经这台 NAS 的一个 UDP 端口转发，比中继服务器快。流量仍是两端之间端到端加密，NAS 看不到内容。">
        ${unsupported && html`<p class="error-text">这个 tailscale（${info.version || '?'}）不能当设备中继：要 ${dr.min_version || info.min_version} 以上、带中继服务器功能的版本（升级 MeowX）。</p>`}
        ${!info.device_id ? html`<p class="hint">先打开喵窝并入网。</p>` : html`
            ${r.success === false && html`<p class="error-text">没能从主控读到中继设置：${stripPeriod(r.error)}</p>`}
            <${Field} label="作为喵窝中继" desc=${(relayStates[state] ?? state) + (message ? ' · ' + stripPeriod(message) : '')}>
                <${Switch} label="作为喵窝中继" checked=${form.enabled} onChange=${(on) => setForm({ ...form, enabled: on })} />
            <//>
            ${last?.error && html`<p class="hint">${stripPeriod(last.error)}</p>`}
            <${Field} label="UDP 端口" desc="缺省 40000。飞牛系统防火墙里已预先放行 40000/udp，改成别的端口要到飞牛的防火墙设置里自己放行">
                <${NumberInput} value=${form.port} min=${1024} max=${65535} placeholder="40000" onChange=${(v) => setForm({ ...form, port: v })} />
            <//>
            <${Field} label="静态地址" desc="可选，对外公布的 公网IP:端口，用逗号分隔，最多 4 个（IPv6 加方括号）" wide>
                <${TextInput} mono value=${form.eps} placeholder="203.0.113.7:40000" onChange=${(v) => setForm({ ...form, eps: v })} />
            <//>
            <${Field} label="DDNS 域名" desc="可选，家里 IP 会变时填写，本机每 5 分钟解析一次" wide>
                <${TextInput} value=${form.ddns} placeholder="home.example.com" onChange=${(v) => setForm({ ...form, ddns: v })} />
            <//>
            ${dr.can_share && html`<${Field} label="共享范围">
                <${Select} value=${form.share} onChange=${(v) => setForm({ ...form, share: v })} options=${[['self', '只给自己的设备用'], ['all', '网络里的所有成员']]} />
            <//>`}
            <div class="card__actions" style="justify-content:flex-start;margin-top:8px">
                <${Button} kind="primary" disabled=${busy} onClick=${save}>${busy ? '正在保存…' : '保存'}<//>
            </div>
            ${r.enabled && html`<p class="hint">NAS 在路由器后面时，需要在路由器上把 UDP ${port} 映射到这台 NAS。映射后外网地址或端口不同时，把映射后的 公网IP:端口 写进静态地址，主控才能在会话上报之前认出这台中继。</p>`}
            ${r.enabled && net === null && html`<p class="muted">正在检测 NAT…</p>`}
            ${r.enabled && net?.success && net.mapping_varies === true && html`<p class="error-text">当前网络难以被外网访问（NAT 映射随目标变化），建议填写静态地址并做端口映射。</p>`}
            ${r.enabled && net?.success && (net.global_v4 || net.global_v6) && html`<p class="hint">中继服务器看到的公网地址：${[net.global_v4, net.global_v6].filter(Boolean).join(', ')}</p>`}
            ${mine && (sessions.length > 0 || mine.unmatched_sessions > 0) && html`
                <div class="section-title">正在经本机中继（${sessions.length}）</div>
                <div class="list">${sessions.map((x) => html`<div class="item">
                    <div class="item__main"><div class="item__name">${end(x.a)} ↔ ${end(x.b)}</div>
                        <div class="item__meta">${formatBytes(x.bytes ?? 0)}</div></div>
                </div>`)}</div>
                ${mine.unmatched_sessions > 0 && html`<p class="hint">另有 ${mine.unmatched_sessions} 个未识别的连接</p>`}`}
            ${!mine && local?.sessions?.length > 0 && html`
                <div class="section-title">正在经本机中继（${local.sessions.length}）</div>
                <div class="list">${local.sessions.map((x) => html`<div class="item">
                    <div class="item__main"><div class="item__name mono">${(x.clients ?? []).map((c) => endpointName(c.endpoint, peers) || c.endpoint || '?').join(' ↔ ')}</div>
                        <div class="item__meta">${formatBytes((x.clients ?? []).reduce((n, c) => n + (c.bytes_tx ?? 0), 0))}</div></div>
                </div>`)}</div>
                <p class="hint">主控不可达：显示本机记录的会话，设备名按本机的设备列表对出（对不出的显示地址）。</p>`}
        `}
    <//>`;
}

function stateLabel(v, applying) {
    if (applying) {
        return ['正在应用…', ''];
    }
    if (!v.settings?.enabled) {
        return ['已关闭', ''];
    }
    if (v.backend == 'Running' && v.self?.online !== false) {
        return ['已连接', 'is-running'];
    }
    if (v.backend == 'NeedsLogin' || v.backend == 'NeedsMachineAuth') {
        return ['未入网', ''];
    }
    if (v.backend == 'Starting') {
        return ['正在连接…', ''];
    }
    return ['未连接', v.state?.error ? 'is-error' : ''];
}

// 访问范围（主控 status 的 access_scope；旧主控没有 = 不显示）
const scopeLabels = { servers: '访问范围：仅服务器', sites: '访问范围：服务器 + 管理员站点', full: '访问范围：完全互通' };

function MeshPanel({ info, onReload }) {
    const [busy, setBusy] = useState(false);
    if (!info) {
        return html`<${Card} title="主控" i=${2}><p class="muted">正在向主控读取喵窝信息…</p><//>`;
    }
    const view = info.view ?? {};
    if (view.success === false) {
        return html`<${Card} title="主控" i=${2}><p class="hint">没能从主控读到喵窝信息：${stripPeriod(view.error || '未知原因')}</p>
            <${Button} small onClick=${onReload}>重试<//><//>`;
    }
    const st = view.status ?? {};
    // 老内核的 status 没整理过、没有 in_list：照同一个规则现算（available，或原因不是 not_admin）
    const inList = st.in_list ?? (!!st.available || (!!st.reason && st.reason != 'not_admin'));
    if (!inList) {
        return st.reason == 'not_admin'
            ? html`<${Card} title="主控" i=${2}><p class="hint">这个账号不在主控的喵窝名单里。</p><//>`
            : null;
    }
    const meta = [scopeLabels[st.access_scope], st.joined_admin && `已加入 ${st.joined_admin} 的喵窝`,
        st.device_limit > 0 ? `设备上限：${st.device_limit} 台` : '设备上限：不限'].filter(Boolean);
    const servers = st.servers ?? [];
    const shared = view.devices?.shared_devices ?? [];
    const toggle = async (on) => {
        setBusy(true);
        try {
            await put('/mesh/whitelist', { on });
            toast(on ? '已打开白名单节点经喵窝连线' : '已关闭白名单节点经喵窝连线');
        } catch (err) {
            toast(`没改成功：${stripPeriod(err.message)}`, 'warn');
        } finally {
            setBusy(false);
            onReload();
        }
    };
    return html`<${Card} title="主控" i=${2} desc=${meta.join(' · ')}>
        <${Field} label="白名单节点经喵窝连线" desc="订阅里的白名单服务器节点改经喵窝连接，不占服务器的 IP 白名单名额。需要开着喵窝。">
            <${Switch} label="白名单节点经喵窝连线" checked=${info.whitelist_direct !== false} disabled=${busy} onChange=${toggle} />
        <//>
        ${info.direct
            ? html`<p class="hint">生效中：拉本主控的订阅时会告诉主控，主控为白名单服务器下发经喵窝连接的节点（节点页带「喵窝」小标）。</p>`
            : info.whitelist_direct !== false && html`<p class="hint">打开喵窝并入网成功后生效。</p>`}
        ${servers.length > 0 && html`
            <div class="section-title">可经喵窝连接的服务器（${servers.length}）</div>
            <div class="list">${servers.map((x) => html`<div class="item">
                <div class="item__main">
                    <div class="item__name">${x.name}</div>
                    <div class="item__meta mono">${x.mesh_ip}</div>
                </div>
            </div>`)}</div>`}
        ${shared.length > 0 && html`
            <div class="section-title">同网络的设备（${shared.length}）</div>
            <div class="list">${shared.map((d) => d.kind == 'site'
                ? html`<div class="item">
                    <div class="item__main">
                        <div class="item__name">站点 · ${d.username || d.name || '?'}</div>
                        <div class="item__meta mono">${(d.routes ?? []).join(', ')}</div>
                    </div>
                    <span class="badge">站点</span>
                </div>`
                : html`<div class="item">
                    <span class=${'peer-dot' + (d.online ? ' is-online' : '')}></span>
                    <div class="item__main">
                        <div class="item__name">${d.name || d.dns_name}</div>
                        <div class="item__meta">${[d.ipv4, (d.routes ?? []).join(', '), d.username].filter(Boolean).join(' · ')}</div>
                    </div>
                </div>`)}</div>`}
        ${view.devices_error && html`<p class="hint">没能读到设备列表：${stripPeriod(view.devices_error)}</p>`}
        ${!view.devices_error && view.devices?.error && html`<p class="hint">${stripPeriod(view.devices.error)}</p>`}
    <//>`;
}

const formOf = (s) => ({
    networks: s?.networks ?? [],
    force_map: !!s?.force_map,
    host_access: !!s?.host_access,
    hostname: s?.hostname ?? '',
});

export function Mesh({ active, go }) {
    const { panel, status } = useStore();
    const [data, setData] = useState(null);       // { mesh: View, lan: [] }
    const [error, setError] = useState('');
    const [form, setForm] = useState(null);
    const [extra, setExtra] = useState('');       // 候选以外的网段（手填，逗号分隔）
    const [applying, setApplying] = useState(false);
    const [leaving, setLeaving] = useState(false);
    const [panelInfo, setPanelInfo] = useState(null);   // GET /mesh/panel；null = 还在取
    const [paths, setPaths] = useState(null);           // GET /mesh/paths（设备中继开放时 15 秒一次）
    // 表单是否被改过：没改过才跟着取回的状态刷新（填了一半的网段不丢）
    const touched = useRef(false);

    const load = async () => {
        try {
            const r = await get('/mesh');
            setData(r);
            setError('');
            if (!touched.current) {
                const next = formOf(r.mesh?.settings);
                setForm(next);
                setExtra(next.networks.filter((c) => !(r.lan ?? []).includes(c)).join(', '));
            }
        } catch (err) {
            setError(err.message);
        }
    };

    const loadPanel = async () => {
        try {
            setPanelInfo(await get('/mesh/panel'));
        } catch (err) {
            setPanelInfo({ view: { success: false, error: err.message } });
        }
    };
    // 主控那边的信息：打开页面时取一次（不进轮询）
    useEffect(() => {
        if (active && (data?.mesh?.panel_logged_in ?? panel?.logged_in)) {
            loadPanel();
        }
    }, [active, data?.mesh?.panel_logged_in ?? panel?.logged_in]);

    // 主控汇总的路径：主控开放了设备中继、喵窝在跑、页面看得见时每 15 秒一次
    const relayDR = panelInfo?.view?.status?.device_relay;
    const pathsOn = !!(active && relayDR?.enabled && data?.mesh?.settings?.enabled && data?.mesh?.backend == 'Running');
    useEffect(() => {
        if (!pathsOn) {
            return;
        }
        const tick = () => !document.hidden && get('/mesh/paths').then(setPaths, () => { });
        tick();
        const t = setInterval(tick, 15000);
        return () => clearInterval(t);
    }, [pathsOn]);

    useEffect(() => {
        if (!active) {
            return;
        }
        load();
        refreshPanel();
        const t = setInterval(() => !document.hidden && !applying && load(), 5000);
        return () => clearInterval(t);
    }, [active, applying]);

    if (!data || !form) {
        return html`<${Card} title="喵窝">${error
            ? html`<p class="error-text">${stripPeriod(error)}</p><${Button} onClick=${load}>重试<//>`
            : html`<p class="muted">正在载入…</p>`}<//>`;
    }

    const v = data.mesh ?? {};
    const s = v.settings ?? {};
    const lan = data.lan ?? [];
    const loggedIn = !!(v.panel_logged_in ?? panel?.logged_in);
    const [label, cls] = stateLabel(v, applying);
    const peers = v.peers ?? [];
    const sites = v.state?.sites ?? [];
    const self = v.self;

    const setF = (patch) => {
        touched.current = true;
        setForm({ ...form, ...patch });
    };
    const toggleNet = (cidr, on) => setF({ networks: on ? [...form.networks, cidr] : form.networks.filter((c) => c != cidr) });
    const collect = (enabled) => ({
        enabled,
        networks: [...new Set([
            ...form.networks.filter((c) => lan.includes(c)),
            ...extra.split(/[\s,，]+/).map((x) => x.trim()).filter(Boolean),
        ])],
        force_map: form.force_map,
        host_access: form.host_access,
        hostname: form.hostname.trim(),
    });
    const reset = () => {
        touched.current = false;
        load();
    };
    // 入网 / 退出要一两分钟：转圈等它跑完
    const save = async (enabled) => {
        setApplying(true);
        try {
            const res = await put('/mesh', collect(enabled));
            if (res?.error) {
                toast(`喵窝没应用成功：${stripPeriod(res.error)}`, 'warn');
            } else {
                toast(enabled ? '喵窝设置已应用' : '已关闭喵窝');
            }
        } catch (err) {
            toast(`喵窝没应用成功：${stripPeriod(err.message)}`, 'warn');
        } finally {
            touched.current = false;   // 应用完按新状态重新填表
            setApplying(false);
            await load();
            loadPanel();
        }
    };
    const leave = async () => {
        try {
            const res = await post('/mesh/leave');
            toast(res?.warning ? `已退出喵窝，但有一步没成功：${stripPeriod(res.warning)}` : '已退出喵窝', res?.warning ? 'warn' : 'ok');
        } finally {
            setLeaving(false);
            touched.current = false;
            await load();
            loadPanel();
        }
    };

    const toggle = html`<${Switch} label="喵窝" checked=${s.enabled} disabled=${!loggedIn || applying} onChange=${(on) => save(on)} />`;

    return html`<div>
        <${Card} title="喵窝" i=${0} actions=${toggle}
            desc="加入主控的喵窝（Tailscale 协议），把 NAS 所在的局域网开放给同一管理员账号的其它设备，例如在外面用 Mac 访问家里的 NAS。只对管理员账号开放。">
            ${loggedIn
            ? html`<span class=${'status ' + cls}><span class="status__dot"></span><span>${label}</span></span>`
            : html`<p class="hint">请先在「订阅」页登录主控账户（主控要开着喵窝，账号要是管理员）。</p>
                <div style="margin-top:10px"><${Button} kind="primary" onClick=${() => go('profiles')}>去登录<//></div>`}
            ${self?.ip && s.enabled && html`<div class="list" style="margin-top:12px"><div class="item">
                <div class="item__main">
                    <div class="item__mono">${self.ip}</div>
                    <div class="item__meta mono">${[self.dns_name || v.state?.magic_dns, self.relay && `中继 ${self.relay}`].filter(Boolean).join(' · ')}</div>
                </div>
                <span class="badge">本机</span>
            </div></div>`}
            ${v.state?.error && !applying && html`<p class="error-text">${stripPeriod(v.state.error)}</p>`}
            ${s.enabled && sites.length > 0 && html`
                <div class="section-title">开放的网段（${sites.length}）</div>
                <div class="list">${sites.map((x) => html`<div class="item">
                    <div class="item__main">
                        <div class="item__mono">${x.mapped ? x.advertised : x.original}</div>
                        <div class="item__meta">${x.mapped ? `由 ${x.original} 映射而来（这个网段在喵窝里已有人用，主机号不变）` : '原样开放'}</div>
                    </div>
                    ${x.mapped && html`<span class="badge">已映射</span>`}
                </div>`)}</div>`}
        <//>

        ${loggedIn && html`<${Card} title="设置" i=${1}>
            <div class="section-title">要开放的局域网网段</div>
            ${lan.length > 0 && html`<div class="rows">${lan.map((cidr) => html`<label class="rows__row" style="cursor:pointer">
                <input type="checkbox" class="switch" checked=${form.networks.includes(cidr)} onChange=${(e) => toggleNet(cidr, e.currentTarget.checked)} />
                <span class="grow mono" style="font-weight:700">${cidr}</span>
            </label>`)}</div>`}
            <input class="input mono" style="margin:4px 0 6px" placeholder="其它网段，用逗号分隔，例如 192.168.2.0/24" spellcheck="false"
                value=${extra} onInput=${(e) => { touched.current = true; setExtra(e.currentTarget.value); }} />
            <${Field} label="总是映射" desc="没有冲突也用主控映射池里的网段">
                <${Switch} label="总是映射" checked=${form.force_map} onChange=${(on) => setF({ force_map: on })} />
            <//>
            <${Field} label="喵窝里的设备能访问 NAS 本身" desc="NAS 的管理页面、SMB、SSH 等">
                <${Switch} label="喵窝里的设备能访问 NAS 本身" checked=${form.host_access} onChange=${(on) => setF({ host_access: on })} />
            <//>
            <${Field} label="设备名" desc="在喵窝里显示的名字" wide>
                <input class="input" placeholder=${v.hostname || (status?.platform && status.platform != 'fnos' ? 'meowx-nas' : 'fnos')} spellcheck="false" autocomplete="off"
                    value=${form.hostname} onInput=${(e) => setF({ hostname: e.currentTarget.value })} />
            <//>
            <div class="card__actions" style="justify-content:flex-start;margin-top:8px">
                <${Button} kind="primary" disabled=${applying} onClick=${() => save(!!s.enabled)}>
                    ${applying ? '正在应用…' : s.enabled ? '保存并应用' : '保存'}<//>
                ${touched.current && !applying && html`<${Button} onClick=${reset}>还原<//>`}
            </div>
            ${applying && html`<p class="hint">入网或重新申报网段最多要一两分钟，请稍等。</p>`}
        <//>`}

        ${loggedIn && html`<${MeshPanel} info=${panelInfo} onReload=${loadPanel} />`}

        ${loggedIn && relayDR?.enabled && s.enabled && v.backend == 'Running' && html`<${RelayCard} dr=${relayDR} paths=${paths} peers=${peers} />`}

        ${loggedIn && s.enabled && v.backend == 'Running' && html`<${Card} title=${`其它设备（${peers.length}）`} i=${2}>
            ${peers.length == 0
                ? html`<p class="hint">还没有其它设备：在用同一管理员账号登录的 MeowX 里打开「喵窝」即可。</p>`
                : html`<div class="list">${peers.map((p) => html`<div class="item">
                    <span class=${'peer-dot' + (p.online ? ' is-online' : '')}></span>
                    <div class="item__main">
                        <div class="item__name">${p.name || p.dns_name}</div>
                        <div class="item__meta">${[p.ip, (p.routes ?? []).join(', '), p.os, peerPathText(p, paths)].filter(Boolean).join(' · ')}</div>
                    </div>
                </div>`)}</div>`}
            ${linksOf(paths).filter((l) => l.b?.ip && !peers.some((p) => p.ip == l.b.ip)).map((l) => html`<div class="list"><div class="item" style=${l.stale ? 'opacity:.55' : ''}>
                <div class="item__main">
                    <div class="item__name">${l.b.name || l.b.ip}</div>
                    <div class="item__meta">${[l.b.ip, linkPathText(l), l.stale && agoText(l.reported_at)].filter(Boolean).join(' · ')}</div>
                </div>
            </div></div>`)}
        <//>`}

        ${loggedIn && html`<${Card} i=${3}>
            <div class="toolbar">
                <span class="hint" style="flex:1;margin:0;min-width:220px">其它设备经喵窝访问开放的网段；网段已被别的设备占用时会映射到主控映射池里的一段。直连要用 UDP，两端都在严格 NAT 后面时经主控选定的中继转发（端到端加密）。</span>
                ${(s.enabled || self?.ip) && html`<${Button} kind="danger" disabled=${applying} onClick=${() => setLeaving(true)}>退出喵窝<//>`}
            </div>
        <//>`}

        ${leaving && html`<${Dialog} title="退出喵窝？" onClose=${() => setLeaving(false)} actions=${html`
            <${Button} onClick=${() => setLeaving(false)}>取消<//>
            <${Button} kind="danger" onClick=${leave}>退出<//>`}>
            <p class="hint">这台 NAS 会从主控的喵窝里删掉，开放的网段一并撤销。重新打开开关即可再次入网。</p>
        <//>`}
    </div>`;
}
