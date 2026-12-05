(() => {
  const CARD_ID = "jbox-sniffer-card";
  let rafScheduled = false;
  let currentEnabled = true;
  let currentKernel = "mihomo";
  let dirty = false;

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

  function isTargetSettingsTab() {
    if (!location.hash.startsWith("#/settings")) return false;
    const tab = getActiveSettingsTabName();
    if (tab) {
      return tab === "DNS 设置" || tab === "后端设置";
    }
    const q = location.hash.split("?")[1] || "";
    if (q.includes("tab=dns") || q.includes("tab=kernel") || q.includes("tab=backend")) {
      return true;
    }
    const box = document.querySelector("#app .min-h-0.flex-1.overflow-hidden");
    if (!box) return false;
    const txt = box.textContent || "";
    return txt.includes("启用 FakeIP") || txt.includes("额外 TLS 嗅探端口");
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
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return res.json();
  }

  function renderCard(card) {
    const chk = card.querySelector("[data-sniffer-toggle]");
    const badge = card.querySelector("[data-sniffer-badge]");
    const kernelBadge = card.querySelector("[data-sniffer-kernel]");
    const restartBtn = card.querySelector("[data-sniffer-restart]");
    if (!chk || !badge) return;
    chk.checked = !!currentEnabled;
    badge.textContent = currentEnabled ? "已开启" : "已关闭";
    badge.className = currentEnabled
      ? "badge badge-xs badge-success badge-outline"
      : "badge badge-xs badge-ghost";
    if (kernelBadge) {
      kernelBadge.textContent = `当前内核: ${currentKernel || "mihomo"}（Mihomo / sing-box 通用）`;
    }
    if (restartBtn) {
      if (dirty) restartBtn.classList.remove("hidden");
      else restartBtn.classList.add("hidden");
    }
  }

  async function loadProfile(card) {
    try {
      const data = await api("/api/jbox/profile");
      if (data && typeof data === "object") {
        if (typeof data.sniffer === "boolean") {
          currentEnabled = data.sniffer;
        } else if (data.profile && typeof data.profile.sniffer === "boolean") {
          currentEnabled = data.profile.sniffer;
        } else {
          currentEnabled = true;
        }
        if (typeof data.kernel === "string" && data.kernel) {
          currentKernel = data.kernel;
        }
        renderCard(card);
      }
    } catch {}
  }

  function buildCard() {
    const card = document.createElement("div");
    card.id = CARD_ID;
    card.className = "card bg-base-100 border border-base-300/60 mb-3 px-4 py-3 shadow-sm shrink-0";
    card.innerHTML = `
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex flex-col gap-1 min-w-0 flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-sm font-semibold">域名嗅探（Sniffer）</span>
            <span data-sniffer-badge class="badge badge-xs badge-success badge-outline">已开启</span>
            <span data-sniffer-kernel class="text-xs opacity-60">Mihomo / sing-box 通用</span>
            <span data-sniffer-saved class="text-xs text-success opacity-0 transition-opacity">已保存</span>
          </div>
          <div class="text-xs opacity-70">
            从 TLS / HTTP / QUIC 连接中识别真实域名（默认开启，自动跳过内网网段）。搭配外置 DNS（如 mosdns）返回真实 IP 时，可确保按域名分流的策略正常命中。
          </div>
        </div>
        <div class="flex items-center gap-3 shrink-0">
          <button type="button" data-sniffer-restart class="btn btn-xs btn-success btn-outline hidden">重启内核生效</button>
          <label class="inline-flex cursor-pointer items-center gap-2">
            <input type="checkbox" data-sniffer-toggle class="toggle toggle-sm toggle-primary" checked />
          </label>
        </div>
      </div>
    `;

    const chk = card.querySelector("[data-sniffer-toggle]");
    const savedTip = card.querySelector("[data-sniffer-saved]");
    const restartBtn = card.querySelector("[data-sniffer-restart]");

    chk.addEventListener("change", async (e) => {
      const next = !!e.target.checked;
      const prev = currentEnabled;
      chk.disabled = true;
      currentEnabled = next;
      renderCard(card);
      try {
        const res = await api("/api/jbox/profile", {
          method: "PUT",
          body: JSON.stringify({ sniffer: next }),
        });
        if (res && typeof res.sniffer === "boolean") {
          currentEnabled = res.sniffer;
        }
        dirty = true;
        renderCard(card);
        if (savedTip) {
          savedTip.textContent = "已保存（重启内核后生效）";
          savedTip.className = "text-xs text-success transition-opacity";
          setTimeout(() => savedTip.classList.add("opacity-0"), 2500);
        }
      } catch {
        currentEnabled = prev;
        renderCard(card);
        if (savedTip) {
          savedTip.textContent = "保存失败";
          savedTip.className = "text-xs text-error transition-opacity";
          setTimeout(() => savedTip.classList.add("opacity-0"), 2500);
        }
      } finally {
        chk.disabled = false;
      }
    });

    restartBtn.addEventListener("click", async () => {
      restartBtn.disabled = true;
      restartBtn.textContent = "重启中...";
      try {
        await api("/api/jbox/service/core/restart", { method: "POST", body: "{}" });
        dirty = false;
        restartBtn.textContent = "已生效";
        setTimeout(() => {
          restartBtn.disabled = false;
          restartBtn.textContent = "重启内核生效";
          renderCard(card);
        }, 1200);
      } catch {
        restartBtn.disabled = false;
        restartBtn.textContent = "重启内核生效";
      }
    });

    return card;
  }

  function ensureCard() {
    rafScheduled = false;
    const existing = document.getElementById(CARD_ID);
    if (!isTargetSettingsTab()) {
      if (existing) existing.remove();
      return;
    }
    if (existing && document.body.contains(existing)) {
      return;
    }

    const target = findMountTarget();
    if (!target) return;

    const card = buildCard();
    target.container.insertBefore(card, target.before);
    loadProfile(card);
  }

  function scheduleEnsure() {
    if (rafScheduled) return;
    rafScheduled = true;
    requestAnimationFrame(ensureCard);
  }

  const observer = new MutationObserver((mutations) => {
    const card = document.getElementById(CARD_ID);
    const onlySelf = card && mutations.every((m) => card.contains(m.target));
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
