(() => {
  const CARD_ID = "jbox-mosdns-card";
  const LEGACY_TOGGLE_ID = "jbox-legacy-dns-toggle";
  let rafScheduled = false;
  let activeSubTab = "overview";
  let autoRefreshTimer = null;
  let autoRefreshOn = false;
  let lastConfig = null;
  let lastStatus = null;
  let mosdnsEnabled = true;
  let legacyExpanded = false;

  function esc(str) {
    return String(str ?? "")
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function getActiveSettingsTabName() {
    if (!location.hash.startsWith("#/settings")) return "";
    const candidates = document.querySelectorAll("a, button");
    for (const el of candidates) {
      const t = (el.textContent || "").trim();
      if (!t || t.length > 20) continue;
      if (
        t === "订阅管理" || t === "出站节点" || t === "目标分流" || t === "终端分流" ||
        t === "链式代理" || t === "共享网络" || t === "客户端" || t === "DNS 设置" ||
        t === "前端面板" || t === "后端设置"
      ) {
        const cls = el.className || "";
        if (
          cls.includes("btn-primary") || cls.includes("tab-active") || cls.includes("bg-primary") ||
          cls.includes("bg-base-100") || cls.includes("text-primary") ||
          el.getAttribute("aria-selected") === "true" || el.getAttribute("aria-current") === "page"
        ) {
          return t;
        }
      }
    }
    return "";
  }

  function isDnsSettingsTab() {
    if (!location.hash.startsWith("#/settings")) return false;
    const tab = getActiveSettingsTabName();
    if (tab) return tab === "DNS 设置";
    const q = location.hash.split("?")[1] || "";
    if (q.includes("tab=dns")) return true;
    const box = document.querySelector("#app .min-h-0.flex-1.overflow-hidden");
    if (!box) return false;
    return (box.textContent || "").includes("启用 FakeIP");
  }

  function findMountTarget() {
    const box = document.querySelector("#app .min-h-0.flex-1.overflow-hidden");
    if (!box) return null;
    const scroll = box.querySelector(".overflow-y-auto") || box.firstElementChild || box;
    if (!scroll) return null;
    const first = scroll.firstElementChild;
    const container =
      first && first.tagName === "DIV" && !first.classList.contains("card") && first.className.includes("flex-col")
        ? first
        : scroll;
    const snifferCard = document.getElementById("jbox-sniffer-card");
    if (snifferCard && snifferCard.parentElement === container) {
      return { container, before: snifferCard.nextElementSibling };
    }
    return { container, before: container.firstElementChild };
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      ...opts,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
  }

  function showToast(card, msg, isErr = false) {
    const el = card.querySelector("[data-md-toast]");
    if (!el) return;
    el.textContent = msg;
    el.className = isErr
      ? "text-xs text-error font-medium transition-opacity"
      : "text-xs text-success font-medium transition-opacity";
    clearTimeout(el._timer);
    el._timer = setTimeout(() => el.classList.add("opacity-0"), 2600);
  }

  function formatSize(bytes) {
    if (!bytes) return "0 B";
    if (bytes >= 1048576) return `${(bytes / 1048576).toFixed(2)} MB`;
    if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${bytes} B`;
  }

  function actionBadge(action) {
    switch (action) {
      case "local":
        return '<span class="badge badge-xs badge-info badge-outline">国内直连</span>';
      case "remote":
        return '<span class="badge badge-xs badge-primary badge-outline">国外代理</span>';
      case "block_ad":
        return '<span class="badge badge-xs badge-error badge-outline">广告拦截</span>';
      case "block_custom":
        return '<span class="badge badge-xs badge-warning badge-outline">黑名单拦截</span>';
      case "block_qtype65":
        return '<span class="badge badge-xs badge-ghost">屏蔽 HTTPS65</span>';
      case "block_ipv6":
        return '<span class="badge badge-xs badge-ghost">屏蔽 IPv6</span>';
      default:
        return `<span class="badge badge-xs badge-ghost">${esc(action)}</span>`;
    }
  }

  function switchTab(card, tab) {
    activeSubTab = tab;
    card.querySelectorAll("[data-md-tab]").forEach((btn) => {
      const active = btn.getAttribute("data-md-tab") === tab;
      btn.className = active ? "btn btn-xs btn-primary" : "btn btn-xs btn-ghost";
    });
    card.querySelectorAll("[data-md-pane]").forEach((pane) => {
      const show = pane.getAttribute("data-md-pane") === tab;
      pane.classList.toggle("hidden", !show);
    });
    if (tab === "overview") refreshStatus(card);
    if (tab === "config") loadConfig(card);
    if (tab === "logs") refreshLogs(card);
  }

  function renderStatus(card, st) {
    lastStatus = st;
    const badge = card.querySelector("[data-md-state]");
    const meta = card.querySelector("[data-md-meta]");
    const toggle = card.querySelector("[data-md-enable]");
    if (badge) {
      if (st.running) {
        badge.textContent = `运行中 :${st.listenPort || 53}`;
        badge.className = "badge badge-xs badge-success badge-outline";
      } else {
        badge.textContent = "已停止";
        badge.className = "badge badge-xs badge-ghost";
      }
    }
    if (meta) {
      const mem = st.memoryMb ? `${st.memoryMb} MB` : "-";
      meta.textContent = `${st.version || "mosdns"} · 内存 ${mem}`;
    }
    if (toggle && !toggle.disabled) {
      toggle.checked = !!st.enabled;
    }
    mosdnsEnabled = !!st.enabled;
    syncLegacyDnsVisibility(card);

    const m = st.metrics || {};
    const ls = st.logSummary || {};
    const setText = (sel, v) => {
      const el = card.querySelector(sel);
      if (el) el.textContent = v;
    };
    setText("[data-md-total]", String(m.available ? m.totalQueries : ls.total || 0));
    setText(
      "[data-md-hitrate]",
      m.available ? `${m.cacheHitRate || 0}%` : "-"
    );
    setText(
      "[data-md-hitdetail]",
      m.available ? `缓存 ${m.cacheSize || 0} 条 · 乐观命中 ${m.cacheLazyHits || 0}` : "服务未启动"
    );
    setText("[data-md-blocked]", String(ls.blocked || 0));
    setText(
      "[data-md-blockdetail]",
      `广告 ${ls.blockedAd || 0} · 自定义 ${ls.blockedCustom || 0} · Q65 ${ls.blockedQtype65 || 0}`
    );
    setText("[data-md-latency]", m.available ? `${m.avgLatencyMs || 0} ms` : "-");

    // Top blocked & top clients
    const topBlkEl = card.querySelector("[data-md-top-blocked]");
    if (topBlkEl) {
      const arr = Array.isArray(st.topBlocked) ? st.topBlocked : [];
      topBlkEl.innerHTML = arr.length
        ? arr
            .map(
              (it) =>
                `<button type="button" data-md-jump-search="${esc(it.domain)}" class="flex w-full items-center justify-between rounded px-2 py-1 text-left text-xs hover:bg-base-200"><span class="truncate font-mono">${esc(it.domain)}</span><span class="badge badge-xs badge-error badge-outline ml-2 shrink-0">${it.count}</span></button>`
            )
            .join("")
        : '<div class="text-xs opacity-50 px-2 py-2">暂无拦截记录</div>';
    }
    const topCliEl = card.querySelector("[data-md-top-clients]");
    if (topCliEl) {
      const arr = Array.isArray(st.topClients) ? st.topClients : [];
      topCliEl.innerHTML = arr.length
        ? arr
            .map(
              (it) =>
                `<button type="button" data-md-jump-search="${esc(it.client)}" class="flex w-full items-center justify-between rounded px-2 py-1 text-left text-xs hover:bg-base-200"><span class="font-mono">${esc(it.client)}</span><span class="badge badge-xs badge-ghost ml-2 shrink-0">${it.count} 次</span></button>`
            )
            .join("")
        : '<div class="text-xs opacity-50 px-2 py-2">暂无客户端记录</div>';
    }

    // Rule files table
    const rulesEl = card.querySelector("[data-md-rules]");
    if (rulesEl) {
      const rules = Array.isArray(st.rules) ? st.rules : [];
      rulesEl.innerHTML = rules
        .map(
          (r) =>
            `<tr><td class="font-mono text-xs">${esc(r.filename)}</td><td class="text-xs">${(r.lines || 0).toLocaleString()}</td><td class="text-xs">${formatSize(r.sizeBytes)}</td><td class="text-xs opacity-70">${esc(r.updatedAt || "-")}</td></tr>`
        )
        .join("");
    }

    const updInfo = card.querySelector("[data-md-update-info]");
    if (updInfo) {
      if (st.updating) {
        updInfo.textContent = "正在更新规则库...";
      } else if (st.lastUpdateError) {
        updInfo.textContent = `上次更新(${st.lastUpdateAt || "-"}): 部分警告 - ${st.lastUpdateError}`;
      } else if (st.lastUpdateAt) {
        updInfo.textContent = `上次自动/手动更新: ${st.lastUpdateAt}`;
      } else {
        updInfo.textContent = "已内置初始规则库，每周自动校验更新";
      }
    }
  }

  async function refreshStatus(card) {
    try {
      const st = await api("/api/jbox/mosdns/status");
      renderStatus(card, st);
    } catch {}
  }

  function renderConfigForm(card, cfg) {
    lastConfig = cfg;
    const setVal = (sel, v) => {
      const el = card.querySelector(sel);
      if (el) el.value = v ?? "";
    };
    const setChk = (sel, v) => {
      const el = card.querySelector(sel);
      if (el) el.checked = !!v;
    };
    setVal("[data-md-port]", cfg.listenPort || 53);
    setVal("[data-md-cache]", cfg.cacheSize || 16384);
    setVal("[data-md-interval]", cfg.updateIntervalHours || 168);
    setVal("[data-md-local]", (cfg.localUpstreams || []).join("\n"));
    setVal("[data-md-remote]", (cfg.remoteUpstreams || []).join("\n"));
    setVal("[data-md-custom-proxy]", cfg.customProxy || "");
    setChk("[data-md-use-proxy]", cfg.useLocalProxy !== false);
    setChk("[data-md-adblock]", cfg.adBlock !== false);
    setChk("[data-md-q65]", cfg.blockQtype65 !== false);
    setChk("[data-md-ipv6]", !!cfg.blockIpv6);
    setChk("[data-md-autoupdate]", cfg.autoUpdate !== false);
    setVal("[data-md-whitelist]", cfg.whitelist || "");
    setVal("[data-md-blacklist]", cfg.blacklist || "");
    setVal("[data-md-hosts]", cfg.hosts || "");
  }

  async function loadConfig(card) {
    try {
      const cfg = await api("/api/jbox/mosdns/config");
      renderConfigForm(card, cfg);
    } catch {}
  }

  function readConfigForm(card) {
    const getVal = (sel) => (card.querySelector(sel)?.value || "").trim();
    const getChk = (sel) => !!card.querySelector(sel)?.checked;
    const splitLines = (s) =>
      s
        .split(/\r?\n/)
        .map((x) => x.trim())
        .filter(Boolean);
    return {
      ...(lastConfig || {}),
      enabled: !!card.querySelector("[data-md-enable]")?.checked,
      listenPort: parseInt(getVal("[data-md-port]"), 10) || 53,
      cacheSize: parseInt(getVal("[data-md-cache]"), 10) || 16384,
      updateIntervalHours: parseInt(getVal("[data-md-interval]"), 10) || 168,
      localUpstreams: splitLines(getVal("[data-md-local]")),
      remoteUpstreams: splitLines(getVal("[data-md-remote]")),
      useLocalProxy: getChk("[data-md-use-proxy]"),
      customProxy: getVal("[data-md-custom-proxy]"),
      adBlock: getChk("[data-md-adblock]"),
      blockQtype65: getChk("[data-md-q65]"),
      blockIpv6: getChk("[data-md-ipv6]"),
      autoUpdate: getChk("[data-md-autoupdate]"),
      whitelist: card.querySelector("[data-md-whitelist]")?.value || "",
      blacklist: card.querySelector("[data-md-blacklist]")?.value || "",
      hosts: card.querySelector("[data-md-hosts]")?.value || "",
    };
  }

  async function refreshLogs(card) {
    const search = (card.querySelector("[data-md-log-search]")?.value || "").trim();
    const action = card.querySelector("[data-md-log-action]")?.value || "all";
    const tbody = card.querySelector("[data-md-log-body]");
    const stat = card.querySelector("[data-md-log-stat]");
    if (!tbody) return;
    try {
      const qs = new URLSearchParams({ search, action, limit: "150" });
      const data = await api(`/api/jbox/mosdns/logs?${qs.toString()}`);
      const records = Array.isArray(data.records) ? data.records : [];
      const sum = data.summary || {};
      if (stat) {
        stat.textContent = `近期采样 ${sum.total || 0} 条 · 国内 ${sum.local || 0} · 国外 ${sum.remote || 0} · 拦截 ${sum.blocked || 0}（显示 ${records.length} 条）`;
      }
      if (!records.length) {
        tbody.innerHTML = '<tr><td colspan="6" class="text-center text-xs opacity-50 py-6">暂无匹配的解析记录</td></tr>';
        return;
      }
      tbody.innerHTML = records
        .map(
          (r) =>
            `<tr>
              <td class="font-mono text-xs opacity-70 whitespace-nowrap">${esc(r.time)}</td>
              <td class="font-mono text-xs whitespace-nowrap">${esc(r.client)}</td>
              <td class="font-mono text-xs max-w-[260px] truncate" title="${esc(r.domain)}">${esc(r.domain)}</td>
              <td class="font-mono text-xs">${esc(r.qtype)}</td>
              <td class="whitespace-nowrap">${actionBadge(r.action)}</td>
              <td class="font-mono text-xs opacity-70 whitespace-nowrap">${esc(r.elapsed)}</td>
            </tr>`
        )
        .join("");
    } catch (e) {
      tbody.innerHTML = `<tr><td colspan="6" class="text-center text-xs text-error py-4">加载日志失败: ${esc(e.message)}</td></tr>`;
    }
  }

  function stopAutoRefresh() {
    if (autoRefreshTimer) {
      clearInterval(autoRefreshTimer);
      autoRefreshTimer = null;
    }
  }

  function buildCard() {
    const card = document.createElement("div");
    card.id = CARD_ID;
    card.className = "card bg-base-100 border border-base-300/60 mb-3 px-4 py-3.5 shadow-sm shrink-0";
    card.innerHTML = `
      <div class="flex flex-wrap items-center justify-between gap-2 pb-2.5 border-b border-base-300/50">
        <div class="flex flex-col gap-0.5 min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-sm font-semibold">内置 MosDNS 分流与去广告引擎</span>
            <span data-md-state class="badge badge-xs badge-ghost">检测中...</span>
            <span data-md-meta class="text-xs opacity-60"></span>
            <span data-md-toast class="text-xs opacity-0 transition-opacity"></span>
          </div>
          <div class="text-xs opacity-70">
            独立服务运行（重启代理内核不断 DNS），监听 53 端口；国内直连走防回环标记，国外 DoH 自动经 J-box 代理出站。
          </div>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" data-md-restart class="btn btn-xs btn-ghost border border-base-300">重启</button>
          <button type="button" data-md-flush class="btn btn-xs btn-ghost border border-base-300">清缓存</button>
          <button type="button" data-md-update class="btn btn-xs btn-outline btn-primary">更新规则</button>
          <label class="inline-flex cursor-pointer items-center gap-1.5 ml-1">
            <input type="checkbox" data-md-enable class="toggle toggle-sm toggle-primary" />
          </label>
        </div>
      </div>

      <div class="flex items-center gap-1.5 mt-2.5 mb-3">
        <button type="button" data-md-tab="overview" class="btn btn-xs btn-primary">状态与统计</button>
        <button type="button" data-md-tab="config" class="btn btn-xs btn-ghost">配置与名单</button>
        <button type="button" data-md-tab="logs" class="btn btn-xs btn-ghost">实时查询日志</button>
      </div>

      <!-- Overview Pane -->
      <div data-md-pane="overview" class="flex flex-col gap-3">
        <div class="grid grid-cols-2 md:grid-cols-4 gap-2">
          <div class="rounded-lg border border-base-300/50 bg-base-200/40 px-3 py-2">
            <div class="text-xs opacity-60">累计查询数</div>
            <div data-md-total class="text-lg font-bold font-mono mt-0.5">-</div>
            <div class="text-[11px] opacity-50">自本次启动</div>
          </div>
          <div class="rounded-lg border border-base-300/50 bg-base-200/40 px-3 py-2">
            <div class="text-xs opacity-60">缓存命中率</div>
            <div data-md-hitrate class="text-lg font-bold font-mono text-success mt-0.5">-</div>
            <div data-md-hitdetail class="text-[11px] opacity-50 truncate">-</div>
          </div>
          <div class="rounded-lg border border-base-300/50 bg-base-200/40 px-3 py-2">
            <div class="text-xs opacity-60">近期拦截</div>
            <div data-md-blocked class="text-lg font-bold font-mono text-error mt-0.5">-</div>
            <div data-md-blockdetail class="text-[11px] opacity-50 truncate">-</div>
          </div>
          <div class="rounded-lg border border-base-300/50 bg-base-200/40 px-3 py-2">
            <div class="text-xs opacity-60">平均响应耗时</div>
            <div data-md-latency class="text-lg font-bold font-mono text-primary mt-0.5">-</div>
            <div class="text-[11px] opacity-50">含本地缓存加速</div>
          </div>
        </div>

        <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
          <div class="rounded-lg border border-base-300/50 p-2.5">
            <div class="text-xs font-semibold mb-1.5 opacity-80">高频拦截域名 Top 8（点击查看日志）</div>
            <div data-md-top-blocked class="flex flex-col gap-0.5"></div>
          </div>
          <div class="rounded-lg border border-base-300/50 p-2.5">
            <div class="text-xs font-semibold mb-1.5 opacity-80">活跃客户端 Top 8（点击查看日志）</div>
            <div data-md-top-clients class="flex flex-col gap-0.5"></div>
          </div>
        </div>

        <div class="rounded-lg border border-base-300/50 p-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2 mb-1.5">
            <span class="text-xs font-semibold opacity-80">内置规则库状态</span>
            <span data-md-update-info class="text-xs opacity-60"></span>
          </div>
          <div class="overflow-x-auto">
            <table class="table table-xs w-full">
              <thead><tr><th>规则文件</th><th>条目数</th><th>体积</th><th>更新时间</th></tr></thead>
              <tbody data-md-rules></tbody>
            </table>
          </div>
        </div>
      </div>

      <!-- Config Pane -->
      <div data-md-pane="config" class="hidden flex flex-col gap-3 text-xs">
        <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
          <label class="form-control">
            <span class="label-text text-xs mb-1">监听端口（默认 53）</span>
            <input type="number" data-md-port class="input input-xs input-bordered font-mono" min="1" max="65535" value="53" />
          </label>
          <label class="form-control">
            <span class="label-text text-xs mb-1">乐观缓存条数</span>
            <input type="number" data-md-cache class="input input-xs input-bordered font-mono" min="512" max="131072" value="16384" />
          </label>
          <label class="form-control">
            <span class="label-text text-xs mb-1">规则自动更新周期</span>
            <select data-md-interval class="select select-xs select-bordered">
              <option value="24">每天 (24h)</option>
              <option value="72">每 3 天</option>
              <option value="168">每周 (7 天)</option>
              <option value="336">每 2 周</option>
            </select>
          </label>
        </div>

        <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
          <label class="form-control">
            <span class="label-text text-xs mb-1">国内上游 DNS（每行一个，自动防回环直连）</span>
            <textarea data-md-local rows="3" class="textarea textarea-xs textarea-bordered font-mono" placeholder="223.5.5.5:53&#10;119.29.29.29:53"></textarea>
          </label>
          <label class="form-control">
            <span class="label-text text-xs mb-1">国外上游 DoH/DNS（每行一个）</span>
            <textarea data-md-remote rows="3" class="textarea textarea-xs textarea-bordered font-mono" placeholder="https://dns.google/dns-query&#10;https://cloudflare-dns.com/dns-query"></textarea>
          </label>
        </div>

        <div class="flex flex-wrap items-center gap-x-5 gap-y-2 py-1">
          <label class="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" data-md-use-proxy class="toggle toggle-xs toggle-primary" checked />
            <span>国外上游走本机 J-box 代理</span>
          </label>
          <label class="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" data-md-adblock class="toggle toggle-xs toggle-primary" checked />
            <span>启用广告拦截 (Hagezi Light)</span>
          </label>
          <label class="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" data-md-q65 class="toggle toggle-xs toggle-primary" checked />
            <span>屏蔽 HTTPS/SVCB (qtype 65)</span>
          </label>
          <label class="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" data-md-ipv6 class="toggle toggle-xs toggle-primary" />
            <span>屏蔽 IPv6 (AAAA)</span>
          </label>
          <label class="inline-flex cursor-pointer items-center gap-1.5">
            <input type="checkbox" data-md-autoupdate class="toggle toggle-xs toggle-primary" checked />
            <span>定时自动更新规则</span>
          </label>
        </div>

        <label class="form-control max-w-md">
          <span class="label-text text-xs mb-1">自定义国外 SOCKS5 代理（留空则自动使用本机 J-box 混合端口）</span>
          <input type="text" data-md-custom-proxy class="input input-xs input-bordered font-mono" placeholder="留空默认 127.0.0.1:7890" />
        </label>

        <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
          <label class="form-control">
            <span class="label-text text-xs mb-1">白名单（强制国内直连，每行一条）</span>
            <textarea data-md-whitelist rows="4" class="textarea textarea-xs textarea-bordered font-mono" placeholder="domain:example.com&#10;full:my.nas.com"></textarea>
          </label>
          <label class="form-control">
            <span class="label-text text-xs mb-1">黑名单（自定义拦截，每行一条）</span>
            <textarea data-md-blacklist rows="4" class="textarea textarea-xs textarea-bordered font-mono" placeholder="domain:ads.example.com"></textarea>
          </label>
          <label class="form-control">
            <span class="label-text text-xs mb-1">自定义 Hosts（域名 IP，每行一条）</span>
            <textarea data-md-hosts rows="4" class="textarea textarea-xs textarea-bordered font-mono" placeholder="nas.jerry.local 172.16.17.10"></textarea>
          </label>
        </div>

        <div class="flex justify-end">
          <button type="button" data-md-save class="btn btn-xs btn-primary">保存配置并重启 MosDNS</button>
        </div>
      </div>

      <!-- Logs Pane -->
      <div data-md-pane="logs" class="hidden flex flex-col gap-2.5">
        <div class="flex flex-wrap items-center gap-2">
          <input type="text" data-md-log-search class="input input-xs input-bordered w-52 font-mono" placeholder="搜索域名或客户端 IP..." />
          <select data-md-log-action class="select select-xs select-bordered">
            <option value="all">全部类型</option>
            <option value="blocked">仅已拦截</option>
            <option value="block_ad">广告拦截</option>
            <option value="block_custom">黑名单拦截</option>
            <option value="local">国内直连</option>
            <option value="remote">国外代理</option>
          </select>
          <button type="button" data-md-log-refresh class="btn btn-xs btn-primary btn-outline">刷新</button>
          <label class="inline-flex cursor-pointer items-center gap-1.5 text-xs ml-1">
            <input type="checkbox" data-md-log-auto class="toggle toggle-xs toggle-success" />
            <span>自动刷新 (3s)</span>
          </label>
          <span data-md-log-stat class="text-xs opacity-60 ml-auto"></span>
        </div>
        <div class="overflow-x-auto max-h-80 overflow-y-auto rounded-lg border border-base-300/50">
          <table class="table table-xs table-pin-rows w-full">
            <thead>
              <tr><th>时间</th><th>客户端</th><th>域名</th><th>类型</th><th>处理结果</th><th>耗时</th></tr>
            </thead>
            <tbody data-md-log-body>
              <tr><td colspan="6" class="text-center text-xs opacity-50 py-6">点击刷新加载日志</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    `;

    // Bind tab switching
    card.querySelectorAll("[data-md-tab]").forEach((btn) => {
      btn.addEventListener("click", () => switchTab(card, btn.getAttribute("data-md-tab")));
    });

    // Click top domain / client -> jump to logs filtered
    card.addEventListener("click", (e) => {
      const btn = e.target.closest("[data-md-jump-search]");
      if (!btn) return;
      const q = btn.getAttribute("data-md-jump-search") || "";
      const inp = card.querySelector("[data-md-log-search]");
      if (inp) inp.value = q;
      switchTab(card, "logs");
    });

    // Master enable toggle
    const enableChk = card.querySelector("[data-md-enable]");
    enableChk.addEventListener("change", async (e) => {
      const enabled = !!e.target.checked;
      enableChk.disabled = true;
      try {
        const base = lastConfig || (await api("/api/jbox/mosdns/config"));
        await api("/api/jbox/mosdns/config", {
          method: "PUT",
          body: JSON.stringify({ ...base, enabled }),
        });
        lastConfig = { ...base, enabled };
        mosdnsEnabled = enabled;
        if (!enabled) legacyExpanded = false;
        syncLegacyDnsVisibility(card);
        showToast(card, enabled ? "MosDNS 已启动" : "MosDNS 已停止");
        await refreshStatus(card);
      } catch (err) {
        enableChk.checked = !enabled;
        showToast(card, `操作失败: ${err.message}`, true);
      } finally {
        enableChk.disabled = false;
      }
    });

    // Restart button
    card.querySelector("[data-md-restart]").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      try {
        await api("/api/jbox/mosdns/action", { method: "POST", body: JSON.stringify({ action: "restart" }) });
        showToast(card, "MosDNS 已重启");
        await refreshStatus(card);
      } catch (err) {
        showToast(card, `重启失败: ${err.message}`, true);
      } finally {
        btn.disabled = false;
      }
    });

    // Flush cache button
    card.querySelector("[data-md-flush]").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      try {
        await api("/api/jbox/mosdns/flush-cache", { method: "POST", body: "{}" });
        showToast(card, "DNS 缓存已清空");
        await refreshStatus(card);
      } catch (err) {
        showToast(card, `清缓存失败: ${err.message}`, true);
      } finally {
        btn.disabled = false;
      }
    });

    // Update rules button
    card.querySelector("[data-md-update]").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      btn.textContent = "更新中...";
      try {
        const res = await api("/api/jbox/mosdns/update-rules", { method: "POST", body: "{}" });
        showToast(card, `已更新 ${res.updated || 0} 份规则并重载`);
        await refreshStatus(card);
      } catch (err) {
        showToast(card, `更新失败: ${err.message}`, true);
      } finally {
        btn.disabled = false;
        btn.textContent = "更新规则";
      }
    });

    // Save config button
    card.querySelector("[data-md-save]").addEventListener("click", async (e) => {
      const btn = e.currentTarget;
      btn.disabled = true;
      btn.textContent = "保存中...";
      try {
        const cfg = readConfigForm(card);
        const res = await api("/api/jbox/mosdns/config", {
          method: "PUT",
          body: JSON.stringify(cfg),
        });
        if (res.config) renderConfigForm(card, res.config);
        showToast(card, "配置已保存并生效");
        await refreshStatus(card);
      } catch (err) {
        showToast(card, `保存失败: ${err.message}`, true);
      } finally {
        btn.disabled = false;
        btn.textContent = "保存配置并重启 MosDNS";
      }
    });

    // Log controls
    const searchInput = card.querySelector("[data-md-log-search]");
    const actionSelect = card.querySelector("[data-md-log-action]");
    card.querySelector("[data-md-log-refresh]").addEventListener("click", () => refreshLogs(card));
    actionSelect.addEventListener("change", () => refreshLogs(card));
    searchInput.addEventListener("keydown", (e) => {
      if (e.key === "Enter") refreshLogs(card);
    });
    card.querySelector("[data-md-log-auto]").addEventListener("change", (e) => {
      autoRefreshOn = !!e.target.checked;
      stopAutoRefresh();
      if (autoRefreshOn) {
        refreshLogs(card);
        autoRefreshTimer = setInterval(() => {
          const cur = document.getElementById(CARD_ID);
          if (!cur || !document.body.contains(cur) || activeSubTab !== "logs") {
            stopAutoRefresh();
            return;
          }
          refreshLogs(cur);
        }, 3000);
      }
    });

    return card;
  }

  function restoreLegacyDnsNodes() {
    document.querySelectorAll("[data-jbox-legacy-dns]").forEach((el) => {
      el.style.display = "";
      el.removeAttribute("data-jbox-legacy-dns");
    });
    const banner = document.getElementById(LEGACY_TOGGLE_ID);
    if (banner) banner.remove();
  }

  function buildLegacyToggleBanner(card) {
    const bar = document.createElement("div");
    bar.id = LEGACY_TOGGLE_ID;
    bar.className =
      "flex flex-wrap items-center justify-between gap-2 rounded-lg border border-dashed border-base-300 bg-base-200/40 px-3.5 py-2 mb-3 text-xs shrink-0";
    bar.innerHTML = `
      <span data-legacy-tip class="opacity-70">内置 MosDNS 已接管 53 端口与全屋解析，原内核 DNS 设置已自动折叠</span>
      <button type="button" data-legacy-btn class="btn btn-xs btn-ghost text-primary">展开内核底层 DNS（高级 / 备用）▾</button>
    `;
    bar.querySelector("[data-legacy-btn]").addEventListener("click", () => {
      legacyExpanded = !legacyExpanded;
      syncLegacyDnsVisibility(card);
    });
    return bar;
  }

  function syncLegacyDnsVisibility(card) {
    if (!card || !card.parentElement) return;
    const container = card.parentElement;
    const legacyNodes = Array.from(container.children).filter(
      (el) =>
        el.id !== CARD_ID &&
        el.id !== "jbox-sniffer-card" &&
        el.id !== LEGACY_TOGGLE_ID &&
        el.tagName !== "SCRIPT" &&
        el.tagName !== "STYLE"
    );

    let banner = document.getElementById(LEGACY_TOGGLE_ID);
    if (!mosdnsEnabled || legacyNodes.length === 0) {
      legacyNodes.forEach((el) => {
        el.style.display = "";
        el.removeAttribute("data-jbox-legacy-dns");
      });
      if (banner) banner.remove();
      return;
    }

    if (!banner || banner.parentElement !== container) {
      if (banner) banner.remove();
      banner = buildLegacyToggleBanner(card);
      container.insertBefore(banner, card.nextElementSibling);
    }

    const shouldHide = !legacyExpanded;
    legacyNodes.forEach((el) => {
      el.setAttribute("data-jbox-legacy-dns", "1");
      el.style.display = shouldHide ? "none" : "";
    });

    const tip = banner.querySelector("[data-legacy-tip]");
    const btn = banner.querySelector("[data-legacy-btn]");
    if (tip) {
      tip.textContent = legacyExpanded
        ? "原内核底层 DNS 设置仅用于内核自身 bootstrap 解析，或停用内置 MosDNS 后的回退模式"
        : "内置 MosDNS 已接管 53 端口与全屋解析，原内核 DNS 设置已自动折叠";
    }
    if (btn) {
      btn.textContent = legacyExpanded ? "收起原内核 DNS 设置 ▴" : "展开内核底层 DNS（高级 / 备用）▾";
    }
  }

  function ensureCard() {
    rafScheduled = false;
    const existing = document.getElementById(CARD_ID);
    if (!isDnsSettingsTab()) {
      stopAutoRefresh();
      restoreLegacyDnsNodes();
      if (existing) existing.remove();
      return;
    }
    if (existing && document.body.contains(existing)) {
      syncLegacyDnsVisibility(existing);
      return;
    }
    const target = findMountTarget();
    if (!target) return;
    const card = buildCard();
    target.container.insertBefore(card, target.before);
    syncLegacyDnsVisibility(card);
    loadConfig(card);
    refreshStatus(card);
  }

  function scheduleEnsure() {
    if (rafScheduled) return;
    rafScheduled = true;
    requestAnimationFrame(ensureCard);
  }

  const observer = new MutationObserver((mutations) => {
    const card = document.getElementById(CARD_ID);
    const banner = document.getElementById(LEGACY_TOGGLE_ID);
    const onlySelf = mutations.every(
      (m) => (card && card.contains(m.target)) || (banner && banner.contains(m.target))
    );
    if (onlySelf) return;
    scheduleEnsure();
  });

  window.addEventListener("hashchange", () => setTimeout(scheduleEnsure, 140));
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", () => {
      const app = document.getElementById("app") || document.body;
      observer.observe(app, { childList: true, subtree: true });
      setTimeout(scheduleEnsure, 350);
    });
  } else {
    const app = document.getElementById("app") || document.body;
    observer.observe(app, { childList: true, subtree: true });
    setTimeout(scheduleEnsure, 350);
  }
})();
