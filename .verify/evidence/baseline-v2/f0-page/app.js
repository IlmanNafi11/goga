// Goga console client v2 (ADR-6): cookie session, hash-routed pages with a
// responsive sidebar, data tables, create dialogs. No framework, no build
// step (single binary). The plaintext key is rendered once, nowhere stored.
"use strict";

const $ = (sel) => document.querySelector(sel);
const status = (msg) => { $("#status").textContent = msg; };

async function api(method, path, body) {
  const res = await fetch("/admin/api" + path, {
    method,
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) return null;
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const err = data && data.error ? data.error : { code: res.status, message: res.statusText };
    if (res.status === 401) showLogin();
    if (res.status === 403 && err.code === "password_required") showPasswordDialog();
    throw new Error(err.code ? `${err.code}: ${err.message}` : err.message);
  }
  return data;
}

function el(tag, text, attrs) {
  const n = document.createElement(tag);
  if (text !== undefined) n.textContent = text;
  for (const [k, v] of Object.entries(attrs || {})) n.setAttribute(k, v);
  return n;
}

// ---- auth views ----
function showLogin() {
  $("#app-view").hidden = true;
  $("#login-view").hidden = false;
  $("#pw-label").hidden = false;
  $("#login-hint").textContent = "Masuk dengan email dan password admin.";
}

function showApp() {
  $("#login-view").hidden = true;
  $("#app-view").hidden = false;
}

function showPasswordDialog() {
  showApp();
  $("#dlg-password").showModal();
}

$("#login-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  $("#login-msg").textContent = "";
  try {
    const out = await api("POST", "/auth/login", { email: f.get("email"), password: f.get("password") || "" });
    ev.target.reset();
    if (out && out.must_change_password) {
      $("#pw-label").hidden = true;
      $("#login-hint").textContent = "Akun belum punya password. Setel password pertama (menu setelah masuk).";
      status("login ok; setel password dari dialog");
      showPasswordDialog();
      return;
    }
    showApp();
    route();
  } catch (e) { $("#login-msg").textContent = e.message; }
});

$("#password-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const pw = new FormData(ev.target).get("password");
  try {
    await api("POST", "/auth/password", { password: pw });
    $("#dlg-password").close();
    status("password disimpan");
    route();
  } catch (e) { $("#password-msg").textContent = e.message; }
});

$("#logout").addEventListener("click", async () => {
  try { await api("POST", "/auth/logout"); } catch { /* already out */ }
  showLogin();
});

// ---- routing (hash-based, one page per menu) ----
const PAGES = ["users", "providers", "logs", "user-detail"];

function route() {
  const name = (location.hash.replace(/^#\//, "") || "users").split("?")[0];
  const page = PAGES.includes(name) ? name : "users";
  for (const p of PAGES) $("#page-" + p).hidden = p !== page;
  for (const a of document.querySelectorAll("#sidebar nav a")) {
    a.classList.toggle("active", a.dataset.page === page);
  }
  if (page === "users") loadUsers().catch((e) => status(e.message));
  if (page === "providers") loadProviders().catch((e) => status(e.message));
  if (page === "logs") loadLogs(false).catch((e) => status(e.message));
  if (page === "user-detail") loadUserDetail().catch((e) => status(e.message));
}

window.addEventListener("hashchange", () => { if (!$("#app-view").hidden) route(); });

$("#sidebar-toggle").addEventListener("click", () => {
  $("#sidebar").classList.toggle("open");
});

// ---- users ----
let currentUserId = null;

async function loadUsers() {
  const tbody = $("#user-table tbody");
  tbody.replaceChildren();
  const data = await api("GET", "/users");
  for (const u of data.users || []) {
    const tr = el("tr");
    for (const v of [u.id, u.email, u.name || "—", u.is_active ? "aktif" : "nonaktif"]) {
      tr.append(el("td", String(v)));
    }
    const td = el("td");
    const btn = el("button", "Detail");
    btn.addEventListener("click", () => {
      currentUserId = u.id;
      $("#user-detail-title").textContent = `Detail User — ${u.email}`;
      location.hash = "#/user-detail";
    });
    td.append(btn);
    tr.append(td);
    tbody.append(tr);
  }
}

$("#btn-add-user").addEventListener("click", () => $("#dlg-user").showModal());

$("#user-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  try {
    await api("POST", "/users", { email: f.get("email"), name: f.get("name") });
    $("#dlg-user").close();
    ev.target.reset();
    status("user dibuat");
    await loadUsers();
  } catch (e) { status(e.message); }
});

// ---- user detail: issue key (no user id input anywhere) ----
$("#btn-issue-key").addEventListener("click", () => {
  const form = $("#issue-form");
  form.hidden = !form.hidden;
  if (!form.hidden) form.elements.expires_at.focus();
});

$("#issue-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const expires = new FormData(ev.target).get("expires_at");
  try {
    const out = await api("POST", `/users/${encodeURIComponent(currentUserId)}/apikeys`, { expires_at: new Date(expires).toISOString() });
    const box = $("#key-once");
    box.hidden = false;
    box.textContent = `id ${out.id} · prefix ${out.api_key_prefix}\nAPI KEY (hanya sekali): ${out.api_key}`;
    ev.target.reset();
    ev.target.hidden = true;
    status("key diterbitkan; salin sekarang");
    await loadKeys();
  } catch (e) { status(e.message); }
});

async function loadKeys() {
  const tbody = $("#key-table tbody");
  tbody.replaceChildren();
  if (!currentUserId) return;
  const data = await api("GET", `/users/${encodeURIComponent(currentUserId)}/apikeys`);
  for (const k of data.api_keys || []) {
    const tr = el("tr");
    for (const v of [k.id, k.api_key_prefix, k.status, k.expires_at, k.created_at]) {
      tr.append(el("td", String(v)));
    }
    const td = el("td");
    if (k.status === "active") {
      const btn = el("button", "Revoke");
      btn.addEventListener("click", async () => {
        try { await api("DELETE", `/apikeys/${k.id}`); status("key dicabut"); await loadKeys(); }
        catch (e) { status(e.message); }
      });
      td.append(btn);
    }
    tr.append(td);
    tbody.append(tr);
  }
}

async function loadUserDetail() {
  $("#issue-form").hidden = true;
  $("#key-once").hidden = true;
  await loadKeys();
}

// ---- providers ----
async function loadProviders() {
  const tbody = $("#provider-table tbody");
  tbody.replaceChildren();
  const data = await api("GET", "/providers");
  for (const p of data.providers || []) {
    const tr = el("tr");
    const conns = (p.connections || []).map((c) => `#${c.id} ${c.api_key_prefix}…`).join(", ");
    for (const v of [p.id, p.name, p.base_url, conns || "—", p.enabled ? "aktif" : "nonaktif"]) {
      tr.append(el("td", String(v)));
    }
    tbody.append(tr);
  }
}

$("#btn-add-provider").addEventListener("click", () => $("#dlg-provider").showModal());

// api_key is never pre-filled; empty means unchanged on update.
$("#provider-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  const body = {
    name: f.get("name"),
    base_url: f.get("base_url"),
    connections: [{ api_key: f.get("api_key") || "", enabled: f.get("enabled") === "on" }],
  };
  try {
    await api("PUT", "/providers/0", body);
    $("#dlg-provider").close();
    ev.target.reset();
    status("provider disimpan");
    await loadProviders();
  } catch (e) { status(e.message); }
});

// ---- logs ----
let nextCursor = null;
function renderLogs(page, append) {
  const tbody = $("#log-table tbody");
  if (!append) tbody.replaceChildren();
  for (const r of page.rows || []) {
    const tr = el("tr");
    for (const v of [r.started_at, r.request_id, r.user_id, r.status, r.error_code || "—", r.attempts, r.latency_ms, r.model]) {
      tr.append(el("td", String(v)));
    }
    tbody.append(tr);
  }
  nextCursor = page.next_cursor || null;
  $("#log-more").hidden = !nextCursor;
}

async function loadLogs(append) {
  const f = new FormData($("#log-form"));
  const qs = new URLSearchParams();
  for (const [k, v] of f) if (v !== "") qs.set(k, v);
  if (append && nextCursor) qs.set("cursor", nextCursor);
  renderLogs(await api("GET", "/logs?" + qs.toString()), append);
}

$("#log-form").addEventListener("submit", (ev) => { ev.preventDefault(); loadLogs(false).catch((e) => status(e.message)); });
$("#log-more").addEventListener("click", () => loadLogs(true).catch((e) => status(e.message)));

for (const btn of document.querySelectorAll("dialog .close")) {
  btn.addEventListener("click", () => btn.closest("dialog").close());
}

(async function init() {
  // Which view? A cheap authenticated probe: /logs with limit=1.
  try {
    await api("GET", "/logs?limit=1");
    showApp();
    route();
  } catch {
    showLogin();
  }
})();
