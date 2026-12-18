(() => {
  const BAR_ID = "jbox-ai-filter-bar";
  let pollTimer = null;
  let rafScheduled = false;
  let currentCfg = { autoOnSub: true, scheduleAuto: true, intervalHours: 6, autoRestart: false, renameToRealRegion: true };

  function getActiveSettingsTabName() {
    if (!location.hash.startsWith("#/settings")) return "";
    // Find the horizontal settings tab links/buttons
    const candidates = document.querySelectorAll("a, button");
    for (const el of candidates) {
      const t = (el.textContent || "").trim();
      if (!t || t.length > 20) continue;
      if (t === "订阅管理" || t === "出站节点" || t === "目标分流" || t === "终端分流" ||
          t === "链式代理" || t === "共享网络" || t === "客户端" || t === "DNS 设置" ||
          t === "前端面板" || t === "后端设置") {
        const cls = el.className || "";
        if (cls.includes("btn-primary") || cls.includes("tab-active") || cls.includes("bg-primary") ||
            cls.includes("bg-base-100") || cls.includes("text-primary") ||
            el.getAttribute("aria-selected") === "true" || el.getAttribute("aria-current") === "page") {
          return t;
        }
      }
    }
    return "";
  }

  function isTargetSettingsTab() {
    if (!location.hash.startsWith("#/settings")) return false;
    const tab = getActiveSettingsTabName();
    if (tab) {
      return tab === "订阅管理" || tab === "出站节点";
    }
    const box = document.querySelector("#app .min-h-0.flex-1.overflow-hidden");
    if (!box) return false;
    const txt = box.textContent || "";
    return txt.includes("订阅分享") || txt.includes("所有-自动") || txt.includes("新增节点组");
  }

  function findMountTarget() {
    const box = document.querySelector("#app .min-h-0.flex-1.overflow-hidden");
    if (!box) return null;
    const scroll = box.querySelector(".overflow-y-auto") || box.firstElementChild || box;
    if (!scroll) return null;
    const first = scroll.firstElementChild;
    if (first && first.tagName === "DIV" && !first.classList.contains("card") && first.className.includes("flex-col")) {
      return { container: first, before: first.firstElementChild };
    }
    return { container: scroll, before: scroll.firstElementChild };
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      ...opts,
    });
    return res.json();
  }

  function renderConfig(bar) {
    const subChk = bar.querySelector("[data-ai-autosub]");
    const schChk = bar.querySelector("[data-ai-schedule]");
    const intSel = bar.querySelector("[data-ai-interval]");
    const rstChk = bar.querySelector("[data-ai-autorestart]");
    const renChk = bar.querySelector("[data-ai-rename]");
    if (!subChk || !schChk || !intSel || !rstChk || !renChk) return;
    subChk.checked = !!currentCfg.autoOnSub;
    schChk.checked = !!currentCfg.scheduleAuto;
    intSel.value = String(currentCfg.intervalHours || 6);
    intSel.disabled = !currentCfg.scheduleAuto;
    rstChk.checked = !!currentCfg.autoRestart;
    renChk.checked = currentCfg.renameToRealRegion !== false;
  }

  async function loadConfig(bar) {
    try {
      const cfg = await api("/api/jbox/probe/ai-filter/config");
      if (cfg && typeof cfg.intervalHours === "number") {
        currentCfg = cfg;
        renderConfig(bar);
      }
    } catch {}
  }

  async function saveConfig(bar) {
    const savedTip = bar.querySelector("[data-ai-saved]");
    try {
      const cfg = await api("/api/jbox/probe/ai-filter/config", {
        method: "PUT",
        body: JSON.stringify(currentCfg),
      });
      if (cfg && typeof cfg.intervalHours === "number") {
        currentCfg = cfg;
        renderConfig(bar);
      }
      if (savedTip) {
        savedTip.textContent = "已保存";
        savedTip.classList.remove("opacity-0");
        setTimeout(() => savedTip.classList.add("opacity-0"), 1500);
      }
    } catch {}
  }

  function renderStatus(bar, st) {
    const btn = bar.querySelector("[data-ai-btn]");
    const stopBtn = bar.querySelector("[data-ai-stop]");
    const info = bar.querySelector("[data-ai-info]");
    const restartBtn = bar.querySelector("[data-ai-restart]");
    if (!btn || !stopBtn || !info || !restartBtn) return;

    if (st.running) {
      btn.disabled = true;
      btn.textContent = "筛选中...";
      stopBtn.classList.remove("hidden");
      info.textContent = `正在检测 ${st.checked || 0}/${st.total || 0} · 已通过 ${st.matched || 0} 个`;
      info.className = "text-xs text-info font-medium";
      restartBtn.classList.add("hidden");
    } else {
      btn.disabled = false;
      btn.textContent = "立即手动筛选";
      stopBtn.classList.add("hidden");
      if (st.lastError) {
        info.textContent = `筛选提示: ${st.lastError}`;
        info.className = "text-xs text-error";
        restartBtn.classList.add("hidden");
      } else if (st.lastRunAt) {
        const grpList = Array.isArray(st.groups) && st.groups.length > 0 ? st.groups.join(" / ") : "无符合节点";
        info.textContent = `上次结果: 匹配 ${st.matched || 0}/${st.total || 0} 个 · 已生成组: ${grpList}`;
        info.className = "text-xs text-success";
        if (Array.isArray(st.groups) && st.groups.length > 0) {
          restartBtn.classList.remove("hidden");
        }
      } else {
        info.textContent = "真实校验出口地区 + gemini.google.com + antigravity.google，自动按地区生成节点组";
        info.className = "text-xs opacity-70";
        restartBtn.classList.add("hidden");
      }
    }
  }

  async function refreshStatus(bar) {
    try {
      const st = await api("/api/jbox/probe/ai-filter");
      renderStatus(bar, st);
      if (st.running && !pollTimer) {
        pollTimer = setInterval(async () => {
          const cur = document.getElementById(BAR_ID);
          if (!cur) {
            clearInterval(pollTimer);
            pollTimer = null;
            return;
          }
          try {
            const next = await api("/api/jbox/probe/ai-filter");
            renderStatus(cur, next);
            if (!next.running) {
              clearInterval(pollTimer);
              pollTimer = null;
              window.dispatchEvent(new CustomEvent("jbox-ai-filter-done", { detail: next }));
            }
          } catch {}
        }, 1500);
      }
    } catch {}
  }

  function buildBar() {
    const bar = document.createElement("div");
    bar.id = BAR_ID;
    bar.className = "card bg-base-100 border border-base-300/60 mb-3 px-4 py-3 shadow-sm shrink-0";
    bar.innerHTML = `
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex flex-col gap-0.5">
          <div class="flex items-center gap-2">
            <span class="text-sm font-semibold">Gemini &amp; Antigravity 节点筛选器</span>
            <span data-ai-saved class="text-xs text-success opacity-0 transition-opacity">已保存</span>
          </div>
          <div data-ai-info class="text-xs opacity-70">正在读取筛选状态...</div>
        </div>
        <div class="flex items-center gap-2">
          <button type="button" data-ai-restart class="btn btn-xs btn-success btn-outline hidden">重启内核生效</button>
          <button type="button" data-ai-stop class="btn btn-sm btn-ghost text-error hidden">停止</button>
          <button type="button" data-ai-btn class="btn btn-sm btn-primary">立即手动筛选</button>
        </div>
      </div>
      <div class="mt-2.5 flex flex-wrap items-center gap-x-5 gap-y-2 border-t border-base-300/50 pt-2 text-xs">
        <label class="inline-flex cursor-pointer items-center gap-2">
          <input type="checkbox" data-ai-autosub class="toggle toggle-xs toggle-primary" />
          <span>订阅更新后自动筛选</span>
        </label>
        <div class="inline-flex items-center gap-2">
          <label class="inline-flex cursor-pointer items-center gap-2">
            <input type="checkbox" data-ai-schedule class="toggle toggle-xs toggle-primary" />
            <span>定时自动筛选</span>
          </label>
          <select data-ai-interval class="select select-xs select-bordered w-24">
            <option value="1">每 1 小时</option>
            <option value="3">每 3 小时</option>
            <option value="6">每 6 小时</option>
            <option value="12">每 12 小时</option>
            <option value="24">每 24 小时</option>
          </select>
        </div>
        <label class="inline-flex cursor-pointer items-center gap-2">
          <input type="checkbox" data-ai-autorestart class="toggle toggle-xs toggle-success" />
          <span>筛完自动重启内核生效</span>
        </label>
        <label class="inline-flex cursor-pointer items-center gap-2">
          <input type="checkbox" data-ai-rename class="toggle toggle-xs toggle-primary" />
          <span>按真实出口重命名节点</span>
        </label>
      </div>
      <div class="mt-2 pt-2 border-t border-base-300/60 flex flex-wrap items-center gap-x-4 gap-y-2 text-xs text-base-content/80">
        <label class="inline-flex cursor-pointer items-center gap-2">
          <input type="checkbox" data-unlock-sched-enabled class="toggle toggle-xs toggle-accent" />
          <span>多平台解锁定时检测（Netflix/Disney+/ChatGPT/Claude/TikTok 等）</span>
        </label>
        <select data-unlock-sched-interval class="select select-bordered select-xs">
          <option value="360">每 6 小时</option>
          <option value="720">每 12 小时</option>
          <option value="1440">每 24 小时</option>
        </select>
        <button type="button" data-unlock-sched-run class="btn btn-xs btn-outline btn-accent">立即检测解锁</button>
        <span data-unlock-sched-status class="text-base-content/60"></span>
      </div>
    `;

    bar.querySelector("[data-ai-autosub]").addEventListener("change", (e) => {
      currentCfg.autoOnSub = e.target.checked;
      saveConfig(bar);
    });
    bar.querySelector("[data-ai-schedule]").addEventListener("change", (e) => {
      currentCfg.scheduleAuto = e.target.checked;
      renderConfig(bar);
      saveConfig(bar);
    });
    bar.querySelector("[data-ai-interval]").addEventListener("change", (e) => {
      currentCfg.intervalHours = Number(e.target.value) || 6;
      saveConfig(bar);
    });
    bar.querySelector("[data-ai-autorestart]").addEventListener("change", (e) => {
      currentCfg.autoRestart = e.target.checked;
      saveConfig(bar);
    });
    bar.querySelector("[data-ai-rename]").addEventListener("change", (e) => {
      currentCfg.renameToRealRegion = e.target.checked;
      saveConfig(bar);
    });

    const unlockEnabledEl = bar.querySelector("[data-unlock-sched-enabled]");
    const unlockIntervalEl = bar.querySelector("[data-unlock-sched-interval]");
    const unlockRunBtn = bar.querySelector("[data-unlock-sched-run]");
    const unlockStatusEl = bar.querySelector("[data-unlock-sched-status]");

    async function loadUnlockSchedule() {
      try {
        const st = await api("/api/jbox/unlock-schedule/status");
        if (st && typeof st.enabled === "boolean") {
          unlockEnabledEl.checked = !!st.enabled;
          unlockIntervalEl.disabled = !st.enabled;
          const iv = String(st.intervalMinutes || 360);
          if ([...unlockIntervalEl.options].some((o) => o.value === iv)) {
            unlockIntervalEl.value = iv;
          }
          unlockRunBtn.disabled = !!st.running;
          unlockStatusEl.textContent = st.running
            ? "检测中..."
            : `已记录 ${st.checkedNodes || 0} 个节点` + (st.lastRunAt ? ` · 上次 ${st.lastRunAt.slice(0, 16).replace("T", " ")}` : "");
        }
      } catch {}
    }

    async function saveUnlockSchedule() {
      try {
        await api("/api/jbox/unlock-schedule/status", {
          method: "PUT",
          body: JSON.stringify({
            enabled: unlockEnabledEl.checked,
            intervalMinutes: Number(unlockIntervalEl.value) || 360,
          }),
        });
        await loadUnlockSchedule();
      } catch {}
    }

    unlockEnabledEl.addEventListener("change", () => {
      unlockIntervalEl.disabled = !unlockEnabledEl.checked;
      saveUnlockSchedule();
    });
    unlockIntervalEl.addEventListener("change", saveUnlockSchedule);
    unlockRunBtn.addEventListener("click", async () => {
      unlockRunBtn.disabled = true;
      unlockStatusEl.textContent = "已触发后台检测...";
      try {
        await api("/api/jbox/unlock-schedule/run", { method: "POST", body: "{}" });
      } catch {}
      setTimeout(loadUnlockSchedule, 1200);
    });
    loadUnlockSchedule();

    bar.querySelector("[data-ai-btn]").addEventListener("click", async () => {
      const btn = bar.querySelector("[data-ai-btn]");
      btn.disabled = true;
      try {
        await api("/api/jbox/probe/ai-filter", { method: "POST", body: JSON.stringify({ all: false }) });
      } catch {}
      await refreshStatus(bar);
    });

    bar.querySelector("[data-ai-stop]").addEventListener("click", async () => {
      try {
        await api("/api/jbox/probe/ai-filter", { method: "DELETE" });
      } catch {}
      await refreshStatus(bar);
    });

    bar.querySelector("[data-ai-restart]").addEventListener("click", async () => {
      const rbtn = bar.querySelector("[data-ai-restart]");
      rbtn.disabled = true;
      rbtn.textContent = "重启中...";
      try {
        await api("/api/jbox/service/core/restart", { method: "POST", body: "{}" });
        rbtn.textContent = "已重启";
        setTimeout(() => location.reload(), 1200);
      } catch {
        rbtn.disabled = false;
        rbtn.textContent = "重启内核生效";
      }
    });

    return bar;
  }

  function ensureBar() {
    rafScheduled = false;
    const existing = document.getElementById(BAR_ID);
    if (!isTargetSettingsTab()) {
      if (existing) existing.remove();
      return;
    }
    if (existing && document.body.contains(existing)) {
      return;
    }

    const target = findMountTarget();
    if (!target) return;

    const bar = buildBar();
    target.container.insertBefore(bar, target.before);
    loadConfig(bar);
    refreshStatus(bar);
  }

  function scheduleEnsure() {
    if (rafScheduled) return;
    rafScheduled = true;
    requestAnimationFrame(ensureBar);
  }

  const observer = new MutationObserver((mutations) => {
    const bar = document.getElementById(BAR_ID);
    const onlySelf = bar && mutations.every((m) => bar.contains(m.target));
    if (onlySelf) return;
    scheduleEnsure();
  });

  window.addEventListener("hashchange", () => setTimeout(scheduleEnsure, 120));
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", () => {
      const app = document.getElementById("app") || document.body;
      observer.observe(app, { childList: true, subtree: true });
      setTimeout(scheduleEnsure, 300);
    });
  } else {
    const app = document.getElementById("app") || document.body;
    observer.observe(app, { childList: true, subtree: true });
    setTimeout(scheduleEnsure, 300);
  }
})();
