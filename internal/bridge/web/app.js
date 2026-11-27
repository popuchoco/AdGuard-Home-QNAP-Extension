const cards = document.querySelector("#cards");
const notice = document.querySelector("#notice");
const updated = document.querySelector("#updated");
const dialog = document.querySelector("#token-dialog");
const tokenInput = document.querySelector("#token");
const refreshButton = document.querySelector("#refresh");
const labels = { adguard: "AdGuard Home", uptime_kuma: "Uptime Kuma", qts: "QNAP NAS", qurouter: "QHora 路由器" };
const stateText = { ok: "正常", stale: "資料過期", unavailable: "無法連線", busy_active_session: "管理工作階段忙碌", indeterminate: "狀態未確認" };
const base = document.querySelector('link[rel="stylesheet"]').getAttribute("href").replace(/\/style\.css$/, "");
let token = sessionStorage.getItem("bridge-token") || "";

function esc(value) { return String(value ?? "").replace(/[&<>"']/g, c => ({ "&":"&amp;", "<":"&lt;", ">":"&gt;", '"':"&quot;", "'":"&#39;" }[c])); }
function ageLabel(seconds) {
  if (seconds < 60) return `${seconds} 秒前更新`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分鐘前更新`;
  return `${Math.floor(seconds / 3600)} 小時前更新`;
}
function statusClass(status) { return status === "ok" ? "ok" : status === "stale" ? "stale" : status; }
function rowsFor(source, data) {
  const rows = [];
  const add = (name, value) => {
    if (value !== undefined && value !== null && value !== "") rows.push(`<li><span>${esc(name)}</span><strong>${esc(value)}</strong></li>`);
  };
  if (source === "adguard") {
    const s = data.status || {}, n = data.stats || {};
    add("DNS 防護", s.protection_enabled ? "已啟用" : "未啟用");
    add("版本", s.version);
    add("DNS 監聽位址", [...(s.dns_addresses || []), s.dns_port ? `連接埠 ${s.dns_port}` : ""].filter(Boolean).join("、"));
    add("DNS 查詢", n.num_dns_queries);
    add("已封鎖查詢", n.num_blocked_filtering);
    add("平均處理時間", n.avg_processing_time === undefined ? null : `${n.avg_processing_time} ms`);
  } else if (source === "uptime_kuma") {
    (data.monitors || []).forEach(m => add(`${m.group ? `${m.group} · ` : ""}${m.name}`, `${m.status}${m.ping === undefined ? "" : ` · ${m.ping} ms`}`));
  } else if (source === "qts") {
    const s = data.system || data.ssh_read_only || {};
    add("機型", s.model);
    add("韌體", s.firmware);
    add("CPU 使用率", s.cpu_usage === undefined ? null : `${s.cpu_usage}%`);
    add("運作時間", s.uptime);
    add("記憶體", s.total_memory_mb ? `${Math.round(s.total_memory_mb - s.free_memory_mb)} / ${Math.round(s.total_memory_mb)} MB` : s.memory?.total_kb ? `${s.memory.used_kb} / ${s.memory.total_kb} KB` : null);
    add("系統溫度", s.system_temperature_c ? `${s.system_temperature_c} °C` : null);
    const storage = data.storage || {};
    (storage.volumes || []).forEach(v => add(`Volume ${v.index || "?"}`, `狀態碼 ${v.status_code || "未知"}${v.type ? ` · ${v.type}` : ""}`));
    (storage.disks || []).forEach(d => add(d.alias || "磁碟", `${d.health || "SMART 未提供"}${d.temperature_c ? ` · ${d.temperature_c} °C` : ""}`));
    const ssh = data.ssh_read_only;
    if (ssh) {
      add("SSH RAID 摘要", (ssh.raid || []).join(" · "));
      add("檔案系統數量", ssh.filesystems?.length);
    }
  } else if (source === "qurouter") {
    (data.checks || []).forEach(m => add(m.name, m.status));
    if (data.management_url) {
      try {
        const u = new URL(data.management_url);
        if (["http:", "https:"].includes(u.protocol)) rows.push(`<li><span>管理介面</span><a href="${esc(u.href)}" target="_blank" rel="noopener noreferrer">開啟路由器</a></li>`);
      } catch { /* Ignore malformed optional management links. */ }
    }
    if (data.ssh_read_only) {
      add("SSH 運作時間", data.ssh_read_only.uptime);
      const memory = data.ssh_read_only.memory;
      add("SSH 記憶體", memory ? `${memory.used_kb} / ${memory.total_kb} KB` : null);
      (data.ssh_read_only.interfaces || []).slice(0, 4).forEach(n => add(n.name, n.state));
    }
  }
  return rows.length ? `<ul class="detail">${rows.join("")}</ul>` : `<p class="age">目前沒有可顯示的摘要資料</p>`;
}
function render(summary) {
  cards.innerHTML = Object.entries(summary.sources || {}).map(([key, source]) => {
    const status = source.status || "unavailable";
    const limitations = (source.limitations || []).map(esc).join(" · ");
    return `<article class="card"><div class="card-head"><h2>${esc(labels[key] || key)}</h2><span class="badge ${esc(statusClass(status))}">${esc(stateText[status] || status)}</span></div>${rowsFor(key, source.data || {})}<p class="age">${esc(ageLabel(source.age_seconds || 0))}${source.error ? ` · ${esc(source.error)}` : ""}</p>${limitations ? `<p class="age">${limitations}</p>` : ""}</article>`;
  }).join("") || `<p class="empty">尚未收到任何來源資料</p>`;
  updated.textContent = `摘要更新時間：${new Date(summary.generated_at).toLocaleTimeString()}`;
}
async function loadSummary() {
  if (!token) { if (!dialog.open) dialog.showModal(); return; }
  try {
    const response = await fetch(`${base}/api/v1/summary`, { headers: { Authorization: `Bearer ${token}` }, cache: "no-store" });
    if (response.status === 401) {
      token = "";
      sessionStorage.removeItem("bridge-token");
      notice.textContent = "Token 無效或已過期，請重新輸入。";
      if (!dialog.open) dialog.showModal();
      return;
    }
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    render(await response.json());
    notice.textContent = "";
  } catch (error) { notice.textContent = `讀取摘要失敗：${error.message}。請檢查連線後重試。`; }
}
async function refreshAll() {
  if (!token) { dialog.showModal(); return; }
  refreshButton.disabled = true;
  notice.textContent = "正在要求來源更新…";
  try {
    const results = await Promise.all(["adguard", "uptime_kuma", "qts", "qurouter"].map(async source => {
      const response = await fetch(`${base}/api/v1/refresh/${source}`, { method: "POST", headers: { Authorization: `Bearer ${token}` } });
      if (response.status === 429) return "部分來源仍在更新冷卻時間內";
      if (!response.ok && response.status !== 202) throw new Error(`${labels[source]}: HTTP ${response.status}`);
      return "";
    }));
    await new Promise(resolve => setTimeout(resolve, 800));
    await loadSummary();
    const note = results.find(Boolean);
    if (note && !notice.textContent) notice.textContent = note;
  } catch (error) { notice.textContent = `要求更新失敗：${error.message}`; }
  finally { refreshButton.disabled = false; }
}
document.querySelector("#settings").addEventListener("click", () => { tokenInput.value = token; dialog.showModal(); });
document.querySelector("#refresh").addEventListener("click", refreshAll);
document.querySelector("#token-form").addEventListener("submit", event => {
  event.preventDefault();
  if (event.submitter?.value === "cancel") { dialog.close(); return; }
  const next = tokenInput.value.trim();
  if (next.length < 32) { tokenInput.focus(); return; }
  token = next;
  sessionStorage.setItem("bridge-token", token);
  dialog.close();
  loadSummary();
});
loadSummary();
setInterval(loadSummary, 15000);
