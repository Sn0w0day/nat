"use strict";

const $ = (id) => document.getElementById(id);

const state = {
  clients: [],
  rules: [],
  overview: null,
  system: null,
  editingRuleId: null,
  editingClientId: null,
  guideClientId: null,
  pollTimer: null,
  sysTimer: null,
};

const PAGES = {
  dashboard: "仪表盘",
  clients: "客户端",
  rules: "端口映射",
  settings: "设置",
};

function el(tag, attrs = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(attrs)) {
    if (key === "class") node.className = value;
    else if (key === "text") node.textContent = value;
    else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
    else node.setAttribute(key, value);
  }
  for (const child of children) {
    if (child == null) continue;
    node.append(child);
  }
  return node;
}

function setText(node, value) {
  if (node && node.textContent !== value) node.textContent = value;
}

function setClass(node, cls) {
  if (node && node.className !== cls) node.className = cls;
}

function setTitle(node, value) {
  if (node && node.title !== value) node.title = value;
}

function setAttr(node, name, value) {
  if (node && node.getAttribute(name) !== value) node.setAttribute(name, value);
}

// syncRows performs keyed reconciliation so polling updates do not rebuild tables.
function syncRows(tbody, items, keyOf, build, update, emptyText, colspan) {
  if (!tbody.__rows) tbody.__rows = new Map();
  const rows = tbody.__rows;
  if (items.length === 0) {
    for (const [, entry] of rows) entry.el.remove();
    rows.clear();
    if (!tbody.__emptyRow) {
      tbody.__emptyRow = el("tr", {}, el("td", { class: "empty", colspan: String(colspan), text: emptyText }));
      tbody.append(tbody.__emptyRow);
    }
    return;
  }
  if (tbody.__emptyRow) {
    tbody.__emptyRow.remove();
    tbody.__emptyRow = null;
  }
  const seen = new Set();
  let prev = null;
  for (const item of items) {
    const key = keyOf(item);
    seen.add(key);
    let entry = rows.get(key);
    if (!entry) {
      entry = build(item);
      rows.set(key, entry);
    }
    update(entry, item);
    const target = prev ? prev.nextSibling : tbody.firstChild;
    if (entry.el !== target) tbody.insertBefore(entry.el, target);
    prev = entry.el;
  }
  for (const [key, entry] of rows) {
    if (!seen.has(key)) {
      entry.el.remove();
      rows.delete(key);
    }
  }
}

async function api(path, opts = {}) {
  const res = await fetch(path, { credentials: "same-origin", ...opts });
  let body = null;
  try {
    body = await res.json();
  } catch (_) {
    /* empty body */
  }
  if (!res.ok) {
    const message =
      body && body.error && body.error.message
        ? body.error.message
        : `请求失败（HTTP ${res.status}）`;
    const err = new Error(message);
    err.status = res.status;
    throw err;
  }
  return body;
}

function jsonOptions(method, data) {
  return {
    method,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(data),
  };
}

/* ---------- 路由 ---------- */

function currentPage() {
  const hash = location.hash.replace(/^#\//, "");
  return PAGES[hash] ? hash : "dashboard";
}

function navigate() {
  const page = currentPage();
  document.querySelectorAll(".page").forEach((node) => node.classList.add("hidden"));
  const target = $("page-" + page);
  if (target) target.classList.remove("hidden");
  document.querySelectorAll(".nav-item").forEach((node) => {
    node.classList.toggle("active", node.getAttribute("data-page") === page);
  });
  $("page-title").textContent = PAGES[page];
  if (page === "dashboard") refreshSystem();
}

window.addEventListener("hashchange", navigate);

/* ---------- 视图切换 ---------- */

function showLogin() {
  stopPolling();
  closeAllModals();
  $("login-view").classList.remove("hidden");
  $("app-view").classList.add("hidden");
  $("password").value = "";
  $("login-error").classList.add("hidden");
  $("password").focus();
}

async function showDashboard() {
  $("login-view").classList.add("hidden");
  $("app-view").classList.remove("hidden");
  navigate();
  if (await refresh()) {
    startPolling();
    refreshSystem();
  }
}

function startPolling() {
  stopPolling();
  state.pollTimer = setInterval(() => {
    if (!document.hidden) refresh();
  }, 3000);
  state.sysTimer = setInterval(() => {
    if (!document.hidden && currentPage() === "dashboard") refreshSystem();
  }, 5000);
}

function stopPolling() {
  if (state.pollTimer) {
    clearInterval(state.pollTimer);
    state.pollTimer = null;
  }
  if (state.sysTimer) {
    clearInterval(state.sysTimer);
    state.sysTimer = null;
  }
}

async function refresh() {
  try {
    const data = await api("/api/overview");
    state.overview = data;
    state.clients = data.clients || [];
    state.rules = data.rules || [];
    renderServerMeta(data.server || {}, data.totals || {});
    renderStatCards(data.totals || {});
    renderClients();
    renderRules();
    return true;
  } catch (e) {
    if (e.status === 401) {
      showLogin();
      return false;
    }
    toast(e.message);
    return true;
  }
}

async function refreshSystem() {
  try {
    state.system = await api("/api/system");
    if (currentPage() === "dashboard") renderDashboard();
  } catch (e) {
    if (e.status === 401) {
      showLogin();
    }
  }
}

/* ---------- 格式化 ---------- */

function formatBytes(n) {
  n = Number(n) || 0;
  if (n === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return (i === 0 ? String(Math.round(v)) : v.toFixed(1)) + " " + units[i];
}

function formatTime(s) {
  if (!s) return "—";
  const d = new Date(s);
  if (isNaN(d.getTime())) return "—";
  return d.toLocaleString("zh-CN", { hour12: false });
}

function formatUptime(sec) {
  sec = Math.floor(Number(sec) || 0);
  const days = Math.floor(sec / 86400);
  const hours = Math.floor((sec % 86400) / 3600);
  const mins = Math.floor((sec % 3600) / 60);
  if (days > 0) return `${days} 天 ${hours} 小时`;
  if (hours > 0) return `${hours} 小时 ${mins} 分`;
  return `${mins} 分`;
}

/* ---------- 渲染：通用 ---------- */

function renderServerMeta(server, totals) {
  const parts = [];
  if (server.version) parts.push(`v${server.version}`);
  if (server.uptime_seconds != null) parts.push(`运行 ${formatUptime(server.uptime_seconds)}`);
  $("server-meta").textContent = parts.join(" · ");
  $("sidebar-meta").textContent = parts.join(" · ");
}

const statRefs = {};

function statCard(key, label) {
  if (statRefs[key]) return statRefs[key].el;
  const card = el("div", { class: "stat-card" }, el("div", { class: "label", text: label }));
  const value = el("div", { class: "value" });
  const main = el("span");
  const sub = el("small");
  value.append(main, sub);
  card.append(value);
  statRefs[key] = { el: card, main, sub };
  return card;
}

function setStat(key, value, sub) {
  const ref = statRefs[key];
  if (!ref) return;
  setText(ref.main, String(value));
  setText(ref.sub, sub ? " " + sub : "");
}

function renderStatCards(totals) {
  const box = $("stat-cards");
  if (!box.__built) {
    box.append(
      statCard("clients", "在线客户端"),
      statCard("rules", "监听规则"),
      statCard("conns", "活动连接"),
      statCard("traffic", "累计流量"),
    );
    box.__built = true;
  }
  setStat("clients", totals.clients_online || 0, `/ ${totals.clients_total || 0}`);
  setStat("rules", totals.rules_listening || 0, `/ ${totals.rules_total || 0}`);
  setStat("conns", totals.active_conns || 0, "");
  setStat("traffic", formatBytes((totals.bytes_in || 0) + (totals.bytes_out || 0)), "");
}

/* ---------- 渲染：仪表盘 ---------- */

const serverInfoRefs = {};

function renderServerInfo(info) {
  const kv = $("server-info");
  if (!kv.__built) {
    const fields = [
      ["host", "主机名", false],
      ["os", "系统", false],
      ["kernel", "内核", false],
      ["arch", "架构 / CPU", false],
      ["uptime", "运行时长", false],
      ["version", "程序版本", false],
      ["control", "控制端口", true],
      ["admin", "管理端口", true],
      ["bind", "出口绑定", true],
      ["data", "数据文件", true],
    ];
    for (const [key, label, mono] of fields) {
      const dd = el("dd");
      if (mono) dd.className = "mono";
      kv.append(el("div", {}, el("dt", { text: label }), dd));
      serverInfoRefs[key] = dd;
    }
    kv.__built = true;
  }
  const set = (key, value) => setText(serverInfoRefs[key], value || "—");
  if (!info) {
    for (const key of Object.keys(serverInfoRefs)) setText(serverInfoRefs[key], "…");
    return;
  }
  set("host", info.hostname);
  set("os", info.os);
  set("kernel", info.kernel);
  set("arch", `${info.arch} · ${info.num_cpu} 核`);
  set("uptime", formatUptime(info.uptime_seconds));
  set("version", `v${info.version} · ${info.go_version}`);
  set("control", info.control_addr);
  set("admin", info.admin_addr);
  set("bind", info.public_bind_addr);
  set("data", info.data_file);
}

function renderDashboard() {
  const sys = state.system;
  renderServerInfo(sys ? sys.server : null);
  renderResources(sys);
  renderPorts(sys ? sys.ports : null);
}

const resourceRefs = {};

function buildResource(key) {
  const label = el("span");
  const detail = el("span", { class: "muted" });
  const head = el("div", { class: "resource-head" }, label, detail);
  const fill = el("div", { class: "bar-fill" });
  const sub = el("div", { class: "resource-sub" });
  const wrap = el("div", { class: "resource" }, head, el("div", { class: "bar" }, fill), sub);
  resourceRefs[key] = { el: wrap, label, detail, fill, sub };
  return wrap;
}

function updateResource(key, label, available, detail, pct, sub) {
  const ref = resourceRefs[key];
  if (!ref) return;
  setText(ref.label, label);
  if (!available) {
    setText(ref.detail, "当前系统不支持");
    setText(ref.sub, "");
    if (ref.fill.style.width !== "0%") ref.fill.style.width = "0%";
    setClass(ref.fill, "bar-fill");
    return;
  }
  setText(ref.detail, detail);
  const width = Math.min(100, pct) + "%";
  if (ref.fill.style.width !== width) ref.fill.style.width = width;
  setClass(ref.fill, "bar-fill " + (pct >= 90 ? "danger" : pct >= 70 ? "warn" : "ok"));
  setText(ref.sub, sub);
}

function renderResources(sys) {
  const box = $("resource-bars");
  if (!box.__built) {
    box.append(buildResource("mem"), buildResource("disk"));
    box.__built = true;
  }
  const mem = sys ? sys.memory || {} : {};
  if (sys && mem.supported) {
    const pct = mem.total_bytes ? Math.round((mem.used_bytes / mem.total_bytes) * 100) : 0;
    updateResource("mem", "内存使用", true, `${formatBytes(mem.used_bytes)} / ${formatBytes(mem.total_bytes)} · ${pct}%`, pct, `本进程占用 ${formatBytes(mem.process_rss_bytes)}`);
  } else {
    updateResource("mem", "内存使用", false, "", 0, "");
  }
  const disk = sys ? sys.disk || {} : {};
  if (sys && disk.supported) {
    const pct = disk.total_bytes ? Math.round((disk.used_bytes / disk.total_bytes) * 100) : 0;
    updateResource("disk", `磁盘使用（${disk.path}）`, true, `${formatBytes(disk.used_bytes)} / ${formatBytes(disk.total_bytes)} · ${pct}%`, pct, "");
  } else {
    updateResource("disk", "磁盘使用", false, "", 0, "");
  }
}

function renderPorts(ports) {
  const tbody = $("ports-body");
  if (!ports || !ports.supported) {
    for (const [, entry] of tbody.__rows || []) entry.el.remove();
    if (tbody.__rows) tbody.__rows.clear();
    const text = ports ? "当前系统不支持端口扫描（仅 Linux 服务端支持）" : "加载中…";
    if (!tbody.__statusRow) {
      tbody.__statusRow = el("tr", {}, el("td", { class: "empty", colspan: "4" }));
      tbody.append(tbody.__statusRow);
    }
    setText(tbody.__statusRow.firstChild, text);
    return;
  }
  if (tbody.__statusRow) {
    tbody.__statusRow.remove();
    tbody.__statusRow = null;
  }
  syncRows(
    tbody,
    ports.items || [],
    (p) => p.addr + ":" + p.port,
    (p) => {
      const cells = {
        port: el("td", { class: "num" }),
        addr: el("td", {}, el("span", { class: "mono" })),
        process: el("td"),
        owner: el("td", {}, el("span", { class: "status" })),
      };
      const tr = el("tr", {}, cells.port, cells.addr, cells.process, cells.owner);
      return { el: tr, cells };
    },
    (entry, p) => {
      const c = entry.cells;
      setText(c.port, String(p.port));
      setText(c.addr.firstChild, p.addr || "—");
      setText(c.process, p.process || "—");
      setText(c.owner.firstChild, p.natunnel ? "内网穿透" : "其他进程");
      setClass(c.owner.firstChild, p.natunnel ? "status ok" : "status off");
    },
    "暂无监听端口",
    4,
  );
}

/* ---------- 渲染：客户端 ---------- */

function shortToken(token) {
  return token.length > 12 ? token.slice(0, 12) + "…" : token;
}

function renderClients() {
  syncRows(
    $("clients-body"),
    state.clients,
    (c) => c.id,
    (c) => {
      const cells = {};
      cells.name = el("td");
      cells.id = el("td", {}, el("span", { class: "mono" }));
      cells.status = el("td", {}, el("span", { class: "status" }));
      cells.tokenText = el("span", { class: "mono" });
      cells.tokenBtn = el("button", { class: "btn small ghost", "data-action": "copy-token", text: "复制" });
      cells.token = el("td", {}, el("div", { class: "token-cell" }, cells.tokenText, cells.tokenBtn));
      cells.version = el("td");
      cells.remote = el("td", {}, el("span", { class: "mono" }));
      cells.streams = el("td", { class: "num" });
      cells.lastSeen = el("td");
      cells.guideBtn = el("button", { class: "btn small ghost", "data-action": "guide-client", text: "接入" });
      cells.editBtn = el("button", { class: "btn small ghost", "data-action": "edit-client", text: "编辑" });
      cells.delBtn = el("button", { class: "btn small danger", "data-action": "delete-client", text: "删除" });
      cells.actions = el("td", { class: "actions" }, cells.guideBtn, " ", cells.editBtn, " ", cells.delBtn);
      const tr = el("tr", {}, cells.name, cells.id, cells.status, cells.token, cells.version, cells.remote, cells.streams, cells.lastSeen, cells.actions);
      return { el: tr, cells };
    },
    (entry, c) => {
      const k = entry.cells;
      setText(k.name, c.name || "—");
      setText(k.id.firstChild, c.id);
      setText(k.status.firstChild, c.online ? "在线" : "离线");
      setClass(k.status.firstChild, c.online ? "status ok" : "status off");
      setText(k.tokenText, shortToken(c.token || ""));
      setTitle(k.tokenText, c.token || "");
      setAttr(k.tokenBtn, "data-id", c.id);
      setText(k.version, c.version || "—");
      setText(k.remote.firstChild, c.remote_addr || "—");
      setText(k.streams, String(c.active_streams || 0));
      setText(k.lastSeen, formatTime(c.last_seen));
      setAttr(k.guideBtn, "data-id", c.id);
      setAttr(k.editBtn, "data-id", c.id);
      setAttr(k.delBtn, "data-id", c.id);
    },
    "暂无客户端，点击右上角「新增客户端」创建",
    9,
  );
}

/* ---------- 渲染：规则 ---------- */

function setBadge(span, cls, text) {
  setClass(span, `status ${cls}`);
  setText(span, text);
}

function renderRules() {
  const addBtn = $("add-rule-btn");
  const canAdd = state.clients.length > 0;
  if (addBtn.disabled === canAdd) addBtn.disabled = !canAdd;
  setTitle(addBtn, canAdd ? "" : "请先在「客户端」页面新增客户端");

  syncRows(
    $("rules-body"),
    state.rules,
    (r) => r.id,
    (r) => {
      const cells = {};
      cells.name = el("td");
      cells.clientName = el("div");
      cells.clientDetail = el("div", { class: "status-detail" });
      cells.client = el("td", {}, cells.clientName, cells.clientDetail);
      cells.port = el("td", { class: "num" });
      cells.target = el("td", {}, el("span", { class: "mono" }));
      cells.domainText = el("div", { class: "mono" });
      cells.domainBadge = el("span", { class: "status" });
      cells.domainDetail = el("div", { class: "status-detail" });
      cells.retryBtn = el("button", { class: "btn small ghost", "data-action": "retry-cert", text: "重试" });
      cells.domain = el("td", {}, cells.domainText, cells.domainBadge, cells.retryBtn, cells.domainDetail);
      cells.statusBadge = el("span", { class: "status" });
      cells.statusDetail = el("div", { class: "status-detail" });
      cells.status = el("td", {}, cells.statusBadge, cells.statusDetail);
      cells.conns = el("td", { class: "num" });
      cells.bytes = el("td", { class: "num" });
      cells.editBtn = el("button", { class: "btn small ghost", "data-action": "edit", text: "编辑" });
      cells.delBtn = el("button", { class: "btn small danger", "data-action": "delete", text: "删除" });
      cells.actions = el("td", { class: "actions" }, cells.editBtn, " ", cells.delBtn);
      const tr = el("tr", {}, cells.name, cells.client, cells.port, cells.target, cells.domain, cells.status, cells.conns, cells.bytes, cells.actions);
      return { el: tr, cells };
    },
    (entry, r) => {
      const k = entry.cells;
      setText(k.name, r.name);
      setText(k.clientName, r.client_name || r.client_id);
      setText(k.clientDetail, r.client_online === false ? "客户端离线" : "");
      setText(k.port, String(r.public_port));
      setText(k.target.firstChild, r.target);
      if (r.domain) {
        setText(k.domainText, r.domain);
        setClass(k.domainText, "mono");
        const certMap = { active: ["ok", "已签发"], pending: ["warn", "签发中"], error: ["err", "签发失败"], none: ["off", "未绑定"] };
        const [certCls, certText] = certMap[r.cert_status] || ["off", "未绑定"];
        setBadge(k.domainBadge, certCls, certText);
        k.domainBadge.style.display = "";
        k.retryBtn.style.display = r.cert_status === "error" ? "" : "none";
        setAttr(k.retryBtn, "data-id", r.id);
        const lockText = r.access_token ? " · 密钥保护" : "";
        setText(k.domainDetail, r.cert_status === "error" ? r.cert_error || "" : lockText);
      } else {
        setText(k.domainText, "—");
        setClass(k.domainText, "muted");
        k.domainBadge.style.display = "none";
        k.retryBtn.style.display = "none";
        setText(k.domainDetail, r.access_token ? "密钥保护（未绑定域名时无效）" : "");
      }
      const statusMap = { listening: ["ok", "监听中"], disabled: ["off", "已停用"], error: ["err", "异常"] };
      const [statusCls, statusText] = statusMap[r.status] || ["off", r.status || "未知"];
      setBadge(k.statusBadge, statusCls, statusText);
      setText(k.statusDetail, r.error || "");
      setText(k.conns, `${r.active_conns || 0} / ${r.total_conns || 0}`);
      setText(k.bytes, `${formatBytes(r.bytes_in)} / ${formatBytes(r.bytes_out)}`);
      setAttr(k.editBtn, "data-id", r.id);
      setAttr(k.delBtn, "data-id", r.id);
    },
    "暂无规则，点击右上角「新建规则」创建",
    9,
  );
}

/* ---------- 弹窗通用 ---------- */

function showModal(id) {
  $(id).classList.remove("hidden");
}

function hideModal(id) {
  $(id).classList.add("hidden");
}

function closeAllModals() {
  hideModal("modal-backdrop");
  hideModal("client-modal-backdrop");
  state.editingRuleId = null;
  state.editingClientId = null;
}

/* ---------- 规则弹窗 ---------- */

function openRuleModal(rule) {
  state.editingRuleId = rule ? rule.id : null;
  $("modal-title").textContent = rule ? "编辑规则" : "新建规则";
  $("modal-error").classList.add("hidden");
  $("rule-name").value = rule ? rule.name : "";
  $("rule-port").value = rule ? String(rule.public_port) : "";
  $("rule-target").value = rule ? rule.target : "";
  $("rule-domain").value = rule ? rule.domain || "" : "";
  $("rule-access-token").value = rule ? rule.access_token || "" : "";
  $("rule-access-token").placeholder = rule
    ? "留空则取消密钥保护（至少 16 个字符）"
    : "留空则任何人可访问（至少 16 个字符）";
  $("rule-enabled").checked = rule ? !!rule.enabled : true;
  const select = $("rule-client");
  select.replaceChildren();
  for (const c of state.clients) {
    select.append(
      el("option", {
        value: c.id,
        text: `${c.name}（${c.id}）${c.online ? "" : " · 离线"}`,
      }),
    );
  }
  if (rule) {
    select.value = rule.client_id;
  }
  showModal("modal-backdrop");
  $("rule-name").focus();
}

function modalError(message) {
  const node = $("modal-error");
  if (!message) {
    node.classList.add("hidden");
    node.textContent = "";
    return;
  }
  node.textContent = message;
  node.classList.remove("hidden");
}

async function saveRule(event) {
  event.preventDefault();
  modalError("");
  const payload = {
    name: $("rule-name").value.trim(),
    client_id: $("rule-client").value,
    public_port: Number($("rule-port").value),
    target: $("rule-target").value.trim(),
    domain: $("rule-domain").value.trim(),
    access_token: $("rule-access-token").value.trim(),
    enabled: $("rule-enabled").checked,
  };
  if (!payload.name) {
    modalError("请填写规则名称");
    return;
  }
  if (!payload.client_id) {
    modalError("请选择客户端");
    return;
  }
  if (!Number.isInteger(payload.public_port) || payload.public_port < 1 || payload.public_port > 65535) {
    modalError("出口端口必须在 1-65535 之间");
    return;
  }
  if (!payload.target) {
    modalError("请填写目标地址");
    return;
  }
  const saveBtn = $("modal-save");
  saveBtn.disabled = true;
  try {
    if (state.editingRuleId) {
      await api(`/api/rules/${encodeURIComponent(state.editingRuleId)}`, jsonOptions("PUT", payload));
      toast("规则已更新");
    } else {
      await api("/api/rules", jsonOptions("POST", payload));
      toast("规则已创建");
    }
    hideModal("modal-backdrop");
    await refresh();
  } catch (e) {
    modalError(e.message);
  } finally {
    saveBtn.disabled = false;
  }
}

async function deleteRule(id) {
  const rule = state.rules.find((r) => r.id === id);
  if (!rule) return;
  if (!confirm(`确定删除规则「${rule.name}」吗？`)) return;
  try {
    await api(`/api/rules/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
    });
    toast("规则已删除");
    await refresh();
  } catch (e) {
    toast(e.message);
  }
}

async function retryCert(id) {
  const rule = state.rules.find((r) => r.id === id);
  if (!rule) return;
  try {
    await api(
      `/api/rules/${encodeURIComponent(id)}`,
      jsonOptions("PUT", {
        name: rule.name,
        client_id: rule.client_id,
        public_port: rule.public_port,
        target: rule.target,
        domain: rule.domain,
        access_token: rule.access_token || "",
        enabled: rule.enabled,
      }),
    );
    toast("已触发证书重试");
    await refresh();
  } catch (e) {
    toast(e.message);
  }
}

/* ---------- 客户端弹窗 ---------- */

function randomToken() {
  const bytes = new Uint8Array(24);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

function openClientModal(client) {
  state.editingClientId = client ? client.id : null;
  $("client-modal-title").textContent = client ? "编辑客户端" : "新增客户端";
  $("client-modal-error").classList.add("hidden");
  $("client-id").value = client ? client.id : "";
  $("client-id").disabled = !!client;
  $("client-id").placeholder = client
    ? ""
    : "留空自动生成，也可自定义（字母、数字、_ 或 -）";
  $("client-name").value = client ? client.name : "";
  $("client-token").value = "";
  $("client-token").placeholder = client
    ? "留空保持不变（至少 16 个字符）"
    : "留空自动生成（至少 16 个字符）";
  $("client-token-gen").classList.toggle("hidden", !client);
  showModal("client-modal-backdrop");
  if (client) {
    $("client-name").focus();
  } else {
    $("client-id").focus();
  }
}

function clientModalError(message) {
  const node = $("client-modal-error");
  if (!message) {
    node.classList.add("hidden");
    node.textContent = "";
    return;
  }
  node.textContent = message;
  node.classList.remove("hidden");
}

async function saveClient(event) {
  event.preventDefault();
  clientModalError("");
  const name = $("client-name").value.trim();
  const token = $("client-token").value.trim();
  if (!name) {
    clientModalError("请填写显示名称");
    return;
  }
  if (token && token.length < 16) {
    clientModalError("Token 至少 16 个字符");
    return;
  }
  const saveBtn = $("client-modal-save");
  saveBtn.disabled = true;
  try {
    let created = null;
    if (state.editingClientId) {
      await api(
        `/api/clients/${encodeURIComponent(state.editingClientId)}`,
        jsonOptions("PUT", { name, token }),
      );
      toast("客户端已更新");
    } else {
      const id = $("client-id").value.trim();
      created = await api("/api/clients", jsonOptions("POST", { id, name, token }));
      toast("客户端已创建");
    }
    hideModal("client-modal-backdrop");
    await refresh();
    if (created) openGuide(created);
  } catch (e) {
    clientModalError(e.message);
  } finally {
    saveBtn.disabled = false;
  }
}

async function deleteClient(id) {
  const client = state.clients.find((c) => c.id === id);
  if (!client) return;
  if (!confirm(`确定删除客户端「${client.name}」吗？其在线连接将断开。`)) return;
  try {
    await api(`/api/clients/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
    });
    toast("客户端已删除");
    await refresh();
  } catch (e) {
    toast(e.message);
  }
}

async function copyToken(id) {
  const client = state.clients.find((c) => c.id === id);
  if (!client || !client.token) return;
  await copyText(client.token);
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast("Token 已复制");
  } catch (_) {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.append(ta);
    ta.select();
    document.execCommand("copy");
    ta.remove();
    toast("Token 已复制");
  }
}

/* ---------- 修改密码 ---------- */

async function savePassword(event) {
  event.preventDefault();
  const errorNode = $("password-error");
  errorNode.classList.add("hidden");
  const current = $("password-current").value;
  const next = $("password-new").value;
  const confirm = $("password-confirm").value;
  const fail = (msg) => {
    errorNode.textContent = msg;
    errorNode.classList.remove("hidden");
  };
  if (next.length < 8) {
    fail("新密码至少 8 个字符");
    return;
  }
  if (next !== confirm) {
    fail("两次输入的新密码不一致");
    return;
  }
  const btn = $("password-save");
  btn.disabled = true;
  try {
    await api("/api/password", jsonOptions("POST", { current_password: current, new_password: next }));
    $("password-current").value = "";
    $("password-new").value = "";
    $("password-confirm").value = "";
    toast("管理密码已修改");
  } catch (e) {
    fail(e.message);
  } finally {
    btn.disabled = false;
  }
}

/* ---------- 接入指引 ---------- */

function clientEndpoint() {
  const sys = state.system;
  if (sys && sys.server && sys.server.client_endpoint) {
    return sys.server.client_endpoint;
  }
  return location.hostname + ":7000";
}

function guessPlatform() {
  return navigator.userAgent.includes("Mac") ? "darwin-arm64" : "linux-amd64";
}

function openGuide(client) {
  state.guideClientId = client.id;
  $("guide-client").textContent = `${client.name}（${client.id}）`;
  $("guide-platform").value = guessPlatform();
  renderGuide();
  showModal("guide-modal-backdrop");
}

function renderGuide() {
  const client = state.clients.find((c) => c.id === state.guideClientId);
  if (!client) return;
  const platform = $("guide-platform").value;
  const base = location.origin;
  $("guide-download").textContent =
    `curl -fsSL ${base}/download/natunnel-client-${platform} -o natunnel-client && chmod +x natunnel-client`;
  $("guide-config").textContent =
    `server_addr: "${clientEndpoint()}"\nclient_id: "${client.id}"\ntoken: "${client.token}"`;
  $("guide-run").textContent = "./natunnel-client -config client.yaml";
}

async function copyBlock(id) {
  const text = $(id).textContent;
  if (text) await copyText(text);
}

/* ---------- Toast ---------- */

let toastTimer = null;

function toast(message) {
  const node = $("toast");
  node.textContent = message;
  node.classList.remove("hidden");
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => node.classList.add("hidden"), 4000);
}

/* ---------- 事件 ---------- */

$("login-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const errorNode = $("login-error");
  errorNode.classList.add("hidden");
  const btn = $("login-btn");
  btn.disabled = true;
  try {
    await api("/api/login", jsonOptions("POST", { password: $("password").value }));
    $("password").value = "";
    await showDashboard();
  } catch (e) {
    errorNode.textContent = e.message;
    errorNode.classList.remove("hidden");
  } finally {
    btn.disabled = false;
  }
});

$("logout-btn").addEventListener("click", async () => {
  try {
    await api("/api/logout", { method: "POST" });
  } catch (_) {
    /* ignore */
  }
  showLogin();
});

$("refresh-btn").addEventListener("click", () => {
  refresh();
  if (currentPage() === "dashboard") refreshSystem();
});

$("add-rule-btn").addEventListener("click", () => openRuleModal(null));
$("modal-cancel").addEventListener("click", () => hideModal("modal-backdrop"));
$("rule-form").addEventListener("submit", saveRule);

$("add-client-btn").addEventListener("click", () => openClientModal(null));
$("client-modal-cancel").addEventListener("click", () => hideModal("client-modal-backdrop"));
$("client-form").addEventListener("submit", saveClient);
$("client-token-gen").addEventListener("click", () => {
  $("client-token").value = randomToken();
});

$("rule-access-token-gen").addEventListener("click", () => {
  $("rule-access-token").value = randomToken();
});

$("password-form").addEventListener("submit", savePassword);

$("guide-close").addEventListener("click", () => hideModal("guide-modal-backdrop"));
$("guide-platform").addEventListener("change", renderGuide);
document.querySelectorAll("[data-copy]").forEach((btn) => {
  btn.addEventListener("click", () => copyBlock(btn.getAttribute("data-copy")));
});

$("rules-body").addEventListener("click", (event) => {
  const btn = event.target.closest("[data-action]");
  if (!btn) return;
  const id = btn.getAttribute("data-id");
  if (btn.getAttribute("data-action") === "edit") {
    const rule = state.rules.find((r) => r.id === id);
    if (rule) openRuleModal(rule);
  } else if (btn.getAttribute("data-action") === "delete") {
    deleteRule(id);
  } else if (btn.getAttribute("data-action") === "retry-cert") {
    retryCert(id);
  }
});

$("clients-body").addEventListener("click", (event) => {
  const btn = event.target.closest("[data-action]");
  if (!btn) return;
  const id = btn.getAttribute("data-id");
  const action = btn.getAttribute("data-action");
  if (action === "guide-client") {
    const client = state.clients.find((c) => c.id === id);
    if (client) openGuide(client);
  } else if (action === "edit-client") {
    const client = state.clients.find((c) => c.id === id);
    if (client) openClientModal(client);
  } else if (action === "delete-client") {
    deleteClient(id);
  } else if (action === "copy-token") {
    copyToken(id);
  }
});

document.querySelectorAll(".modal-backdrop").forEach((backdrop) => {
  backdrop.addEventListener("click", (event) => {
    if (event.target === backdrop) backdrop.classList.add("hidden");
  });
});

document.addEventListener("visibilitychange", () => {
  if (!document.hidden && state.pollTimer) {
    refresh();
    if (currentPage() === "dashboard") refreshSystem();
  }
});

document.addEventListener("keydown", (event) => {
  if (event.key !== "Escape") return;
  if (!$("modal-backdrop").classList.contains("hidden")) hideModal("modal-backdrop");
  if (!$("client-modal-backdrop").classList.contains("hidden")) hideModal("client-modal-backdrop");
  if (!$("guide-modal-backdrop").classList.contains("hidden")) hideModal("guide-modal-backdrop");
});

/* ---------- 启动 ---------- */

(async function boot() {
  try {
    await api("/api/session");
    await showDashboard();
  } catch (_) {
    showLogin();
  }
})();
