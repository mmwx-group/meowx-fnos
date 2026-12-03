// 本地规则（规格 miaomiaowuC/Design/local-rules.md，五端同一份）：连接页「选去向」与「本地规则」页共用的小函数与请求。
// 规则存在控制服务（settings.json 的 local_rules），输入的规范化、一条规则落到哪个目标、同步了没有都由它算好放在视图里
// （GET /api/local-rules）；这里只管显示与「这条连接命中哪条规则」。
import { get, put, del } from './api.js';
import { update } from './store.js';

export const matchTitle = { domain: '仅此域名', suffix: '含子域名', ip: 'IP' };
export const actionTitle = { direct: '直连', proxy: '代理', reject: '拒绝' };

// 去向文字：直连 / 代理（主代理组名）/ 指定的组名 / 拒绝
export function destText(rule, mainGroup) {
    if (rule.action != 'proxy') {
        return actionTitle[rule.action] || rule.action;
    }
    if (rule.group) {
        return rule.group;
    }
    return mainGroup ? `代理（${mainGroup}）` : '代理';
}

// 去向的颜色档：直连绿、代理强调色、拒绝红；不生效的灰色删除线
export const destClass = (rule) => (rule.inactive ? 'is-off' : 'is-' + rule.action);

// 「代理」实际要走的组（按钮下面那行小字）
export const proxyGroupText = (group, mainGroup) => group || mainGroup || '无代理组';

const isIPLiteral = (s) => /^\d{1,3}(\.\d{1,3}){3}$/.test(s) || (s.includes(':') && /^[0-9a-f:.]+$/.test(s));

// 输入框里敲的像不像 IP（只用来提示「按 IP 匹配」，真正的规范化在控制服务）
export function looksLikeIP(input) {
    let s = String(input ?? '').trim().toLowerCase().replace(/^[a-z][a-z0-9+.-]*:\/\//, '').replace(/[/?#].*$/, '').replace(/^.*@/, '');
    const bracket = s.match(/^\[([^\]]+)\](:\d*)?$/);
    if (bracket) {
        return isIPLiteral(bracket[1]);
    }
    if ((s.match(/:/g) || []).length == 1) {
        s = s.replace(/:\d*$/, '');
    }
    return isIPLiteral(s);
}

// 一条连接按什么建规则：有域名（含嗅探出来的）按域名，没有就按目标 IP。回 { value, isIP }，都没有回 null
export function connTarget(m) {
    const hosts = [m?.host, m?.sniffHost].map((h) => String(h || '').toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')).filter(Boolean);
    const domain = hosts.find((h) => !isIPLiteral(h));
    if (domain) {
        return { value: domain, isIP: false };
    }
    const ip = hosts[0] || String(m?.destinationIP || '').toLowerCase();
    return ip ? { value: ip, isIP: true } : null;
}

// 这个目标命中哪条规则（按列表顺序第一条，同内核的匹配顺序；父域名的「含子域名」规则也算）
export function findRule(rules, target) {
    for (const r of rules ?? []) {
        if (target.isIP) {
            if (r.match == 'ip' && r.value == target.value) {
                return r;
            }
        } else if (r.match == 'domain' ? r.value == target.value
            : r.match == 'suffix' && (target.value == r.value || target.value.endsWith('.' + r.value))) {
            return r;
        }
    }
    return null;
}

// ---------- 请求：回包都是整份视图，放进共用状态（连接页与本地规则页看的是同一份） ----------

const keep = (res) => {
    const { error, was_synced, ...view } = res ?? {};
    update({ localRules: view });
    return res;
};

export const loadLocalRules = async () => keep(await get('/local-rules'));

// body：{ input, match, action, group?, replacing?: {match, value}, to_front? }。回包的 error = 存了但内核没换上（原因是内核说的）
export const saveLocalRule = async (body) => keep(await put('/local-rules', body));

// 回包的 was_synced = 删掉的这条同步过
export const deleteLocalRule = async (rule) =>
    keep(await del(`/local-rules?match=${encodeURIComponent(rule.match)}&value=${encodeURIComponent(rule.value)}`));
