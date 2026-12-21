// Goga console client: talks to /admin/api with the operator's token.
// No framework, no build step (single binary).
"use strict";

const $ = (sel) => document.querySelector(sel);
const status = (msg) => { $("#status").textContent = msg; };

// Token: entered once, kept in sessionStorage (cleared when the tab closes).
let token = sessionStorage.getItem("goga_admin_token") || "";
function auth() {
  if (!token) {
    token = prompt("Bearer token admin (Auth0 atau apikey Goga):") || "";
    sessionStorage.setItem("goga_admin_token", token);
  }
  return { Authorization: "Bearer " + token };
}

async function api(method, path, body) {
  const res = await fetch("/admin/api" + path, {
    method,
    headers: { "Content-Type": "application/json", ...auth() },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 204) return null;
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const err = data && data.error ? data.error : { message: res.statusText };
    if (res.status === 401) {
      token = "";
      sessionStorage.removeItem("goga_admin_token");
    }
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

async function loadUsers() {
  const list = $("#user-list");
  list.replaceChildren();
  const data = await api("GET", "/users");
  for (const u of data.users || []) {
    const li = el("li", `${u.id} · ${u.email} ${u.is_active ? "" : "(nonaktif)"}`);
    list.append(li);
  }
}

async function loadProviders() {
  const list = $("#provider-list");
  list.replaceChildren();
  const data = await api("GET", "/providers");
  for (const p of data.providers || []) {
    const conns = (p.connections || []).map((c) => `#${c.id} ${c.api_key_prefix}…`).join(", ");
    list.append(el("li", `${p.id} · ${p.name} · ${p.base_url} · ${conns}`));
  }
}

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

$("#user-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  try {
    await api("POST", "/users", { email: f.get("email"), name: f.get("name"), auth0_sub: f.get("auth0_sub") });
    ev.target.reset();
    status("user dibuat");
    await loadUsers();
  } catch (e) { status(e.message); }
});

// Publish-once: the plaintext key is rendered here and nowhere else, and the
// box is cleared on the next issue.
$("#key-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  const expires = new Date(f.get("expires_at")).toISOString();
  try {
    const out = await api("POST", `/users/${encodeURIComponent(f.get("user_id"))}/apikeys`, { expires_at: expires });
    const box = $("#key-once");
    box.hidden = false;
    box.textContent = `id ${out.id} · prefix ${out.api_key_prefix}\nAPI KEY (hanya sekali): ${out.api_key}`;
    ev.target.reset();
    status("key diterbitkan; salin sekarang");
  } catch (e) { status(e.message); }
});

// Provider form: api_key is never pre-filled; empty means unchanged on update.
$("#provider-form").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const f = new FormData(ev.target);
  const id = Number(f.get("id") || 0);
  const body = {
    name: f.get("name"),
    base_url: f.get("base_url"),
    connections: [{ api_key: f.get("api_key") || "", enabled: f.get("enabled") === "on" }],
  };
  if (id > 0) body.connections[0].id = Number(f.get("connection_id") || 0);
  try {
    await api("PUT", `/providers/${id}`, body);
    ev.target.reset();
    ev.target.elements.id.value = "0";
    status("provider disimpan");
    await loadProviders();
  } catch (e) { status(e.message); }
});

$("#log-form").addEventListener("submit", (ev) => { ev.preventDefault(); loadLogs(false).catch((e) => status(e.message)); });
$("#log-more").addEventListener("click", () => loadLogs(true).catch((e) => status(e.message)));

(async function init() {
  try {
    await loadUsers();
    await loadProviders();
    await loadLogs(false);
  } catch (e) {
    status(e.message);
  }
})();
