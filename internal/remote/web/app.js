// aig remote — phone client. All text from the session is inserted as text
// nodes (never innerHTML): it is untrusted (file contents, command output).
"use strict";

const $ = (id) => document.getElementById(id);
function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

// ── state ───────────────────────────────────────────────────────────────────
const S = {
  ws: null, authed: false, backoff: 1000,
  sessions: [], attached: null,   // relay session id
  info: null, items: [], nodes: [],
  status: null, live: null, approval: null,
  sentApproval: 0, stdinMode: false,
  public: false, pairCode: null,  // outside the private network
};
const want = () => sessionStorage.getItem("aig.attach"); // aig session id to (re)attach

// The pairing link carries the token in the fragment (never sent to the
// server); keep it and remove it from the address bar.
// A #p= link carries a one-time pairing code instead (public side).
(function takeToken() {
  const p = location.hash.match(/[#&]p=([A-Za-z0-9_-]+)/);
  if (p) {
    S.pairCode = p[1];
    history.replaceState(null, "", location.pathname);
    return;
  }
  const m = location.hash.match(/[#&]k=([A-Za-z0-9_-]+)/);
  if (m) {
    localStorage.setItem("aig.token", m[1]);
    history.replaceState(null, "", location.pathname);
  }
})();

function show(screen) {
  for (const id of ["pair", "list", "chat"]) $(id).hidden = id !== screen;
  $("dock").hidden = screen !== "chat";
  $("back").hidden = screen !== "chat";
  $("state").hidden = screen !== "chat";
  if (screen !== "chat") {
    $("title").textContent = "aig remote";
    $("subtitle").textContent = screen === "list" ? "live sessions" : "";
    document.title = "aig remote";
  }
}

function banner(text) {
  $("banner").hidden = !text;
  $("banner").textContent = text || "";
}

// ── device key (public side) ────────────────────────────────────────────────
// Outside the private network a phone proves who it is with a key made in
// this browser. It is not extractable: scripts can use it but never read it.
function keyStore(mode, fn) {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("aig", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("device");
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const tx = open.result.transaction("device", mode);
      const req = fn(tx.objectStore("device"));
      tx.oncomplete = () => { open.result.close(); resolve(req.result); };
      tx.onerror = tx.onabort = () => { open.result.close(); reject(tx.error); };
    };
  });
}
const loadDevice = () => keyStore("readonly", (s) => s.get("self"));
const saveDevice = (d) => keyStore("readwrite", (s) => s.put(d, "self"));
const forgetDevice = () => keyStore("readwrite", (s) => s.delete("self"));

// keepStorage asks the browser not to evict the key when space runs low.
function keepStorage() {
  if (navigator.storage && navigator.storage.persist) navigator.storage.persist().catch(() => {});
}

const b64url = (buf) => btoa(String.fromCharCode(...new Uint8Array(buf)))
  .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
async function signChallenge(key, nonce) {
  const msg = new TextEncoder().encode(`aig-remote-device-v1\n${location.host}\n${nonce}`);
  return b64url(await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, key, msg));
}
function deviceName() {
  const ua = navigator.userAgent;
  // In this order: Android's user agent also says Linux.
  const os = ["Android", "iPhone", "iPad", "Windows", "Macintosh", "Linux"].find((n) => ua.includes(n)) || "device";
  const br = (ua.match(/Edg|Firefox|Chrome|Safari/) || ["browser"])[0];
  return `${os} ${br === "Edg" ? "Edge" : br}`;
}

// answerChallenge sends the credentials the relay's side asks for.
async function answerChallenge(ws, f) {
  S.public = !!f.public;
  if (!S.public) {
    const token = localStorage.getItem("aig.token");
    if (token) ws.send(JSON.stringify({ type: "auth", token }));
    else askToPair();
    return;
  }
  localStorage.removeItem("aig.token"); // useless here: don't keep it around
  if (S.pairCode) {
    const code = S.pairCode;
    S.pairCode = null;
    const keys = await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, false, ["sign", "verify"]);
    const key = b64url(await crypto.subtle.exportKey("raw", keys.publicKey));
    S.newKey = keys.privateKey;
    ws.send(JSON.stringify({ type: "pair", code, name: deviceName(), key, sig: await signChallenge(keys.privateKey, f.nonce) }));
    return;
  }
  const d = await loadDevice();
  if (d) ws.send(JSON.stringify({ type: "auth", device: d.id, sig: await signChallenge(d.key, f.nonce) }));
  else askToPair();
}

// askToPair closes the link and shows the pairing screen.
function askToPair(error) {
  const ws = S.ws;
  S.ws = null; S.authed = false; S.attached = null;
  if (ws) ws.close();
  banner("");
  $("pair-help").textContent = S.public
    ? "Run /remote pair in aig on a computer in your tailnet (or `aig relay pair` on the relay) and scan the QR code, or enter the link or a recovery code:"
    : "Run /remote in aig and scan the QR code, or paste the relay token:";
  $("pair-token").placeholder = S.public ? "pairing link or recovery code" : "relay token";
  $("pair-token").type = S.public ? "text" : "password";
  $("pair-error").textContent = error || "";
  show("pair");
}

// ── connection ──────────────────────────────────────────────────────────────
function connect() {
  const ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws/client");
  S.ws = ws;
  ws.onmessage = (ev) => {
    let f;
    try { f = JSON.parse(ev.data); } catch { return; }
    if (S.ws !== ws) return;
    if (f.type === "challenge") {
      answerChallenge(ws, f).catch((e) => { if (S.ws === ws) askToPair("This browser can't store a device key: " + e.message); });
      return;
    }
    handle(f);
  };
  ws.onclose = () => {
    if (S.ws !== ws) return;
    S.ws = null;
    S.authed = false;
    banner("Disconnected from the relay — reconnecting…");
    setTimeout(connect, S.backoff);
    S.backoff = Math.min(S.backoff * 2, 15000);
  };
}

function send(f) {
  if (S.ws && S.ws.readyState === WebSocket.OPEN) { S.ws.send(JSON.stringify(f)); return true; }
  banner("Not connected — try again in a moment.");
  return false;
}

function handle(f) {
  switch (f.type) {
    case "error":
      if (f.error === "bad token") {
        localStorage.removeItem("aig.token");
        askToPair("The relay refused this token.");
      } else if (f.error === "unknown device") {
        forgetDevice().catch(() => {});
        askToPair("This phone is no longer paired.");
      } else if (S.public && !S.authed) {
        askToPair(f.error);
      } else banner(f.error);
      return;
    case "paired":
      saveDevice({ id: f.device, key: S.newKey }).catch((e) => banner("Paired for now only: " + e.message));
      S.newKey = null;
      keepStorage();
      return;
    case "sessions":
      S.authed = true; S.backoff = 1000; banner("");
      S.sessions = f.sessions || [];
      onSessions();
      return;
    case "ended":
      if (f.session === S.attached) {
        S.attached = null;
        banner("The session disconnected. It reattaches when aig reconnects.");
        show("list");
      }
      return;
    case "hello": S.info = f.info; renderHeader(); return;
    case "reset": S.items = f.items || []; renderAll(); return;
    case "append": applyAppend(f.from || 0, f.items || []); return;
    case "live": S.live = f.live || null; renderLive(); return;
    case "status": S.status = f.status; renderStatus(); return;
    case "approval": S.approval = f.approval || null; renderApproval(); return;
    case "notice": addNotice(f.notice); return;
  }
}

// ── session list ────────────────────────────────────────────────────────────
function onSessions() {
  const list = S.sessions;
  if (S.attached) {
    if (!list.some((s) => s.session === S.attached)) S.attached = null;
    else { renderList(); return; }
  }
  const w = want();
  const again = w && list.find((s) => s.id === w);
  if (again) { attach(again); return; }
  if (!w && list.length === 1) { attach(list[0]); return; }
  renderList();
  show("list");
}

function renderList() {
  const box = $("sessions");
  box.replaceChildren();
  $("no-sessions").hidden = S.sessions.length > 0;
  for (const s of S.sessions) {
    const b = el("button", "session");
    const chip = el("span", "chip" + (s.approval ? " approval" : s.state && s.state !== "idle" ? " busy" : ""),
      s.approval ? "approval" : s.state || "idle");
    b.append(chip, el("div", "name", s.name || "Untitled"),
      el("div", "meta", `${s.machine} · ${s.dir}`), el("div", "meta", `${s.provider} · ${s.model}`));
    b.onclick = () => attach(s);
    box.append(b);
  }
}

function attach(s) {
  S.attached = s.session;
  sessionStorage.setItem("aig.attach", s.id);
  S.items = []; S.nodes = []; S.live = null; S.approval = null; S.status = null;
  $("transcript").replaceChildren(); $("notices").replaceChildren(); $("footer-line").textContent = "";
  send({ type: "attach", session: s.session });
  show("chat");
}

$("back").onclick = () => {
  sessionStorage.removeItem("aig.attach");
  S.attached = null;
  send({ type: "detach" });
  show("list");
};

// ── transcript ──────────────────────────────────────────────────────────────
const chat = $("chat");
function nearBottom() { return chat.scrollHeight - chat.scrollTop - chat.clientHeight < 120; }
function stick(wasNear) { if (wasNear) chat.scrollTop = chat.scrollHeight; }

function renderAll() {
  const near = true;
  const box = $("transcript");
  box.replaceChildren();
  $("notices").replaceChildren();
  S.nodes = S.items.map(renderItem);
  for (const n of S.nodes) if (n) box.append(n);
  stick(near);
}

function applyAppend(from, items) {
  const near = nearBottom();
  if (from > S.items.length) return; // out of sync; the host resets soon
  for (const n of S.nodes.splice(from)) if (n) n.remove();
  S.items.splice(from, S.items.length - from, ...items);
  for (const it of items) {
    const n = renderItem(it);
    S.nodes.push(n);
    if (n) $("transcript").append(n);
  }
  $("notices").replaceChildren(); // notices belong to the turn just recorded
  stick(near);
}

function renderItem(it) {
  if (it.role === "user") {
    const d = el("div", "msg-user", it.text || "");
    if (it.truncated) d.append(el("div", "hint", "(shortened)"));
    return d;
  }
  if (it.role === "assistant") {
    const d = el("div", "msg-assistant");
    if (it.reasoning) d.append(reasoning(it.reasoning, false));
    if (it.text) { d.append(el("div", "label", "aig")); d.append(md(it.text)); }
    if (it.tools && it.tools.length) {
      const ul = el("ul", "tools");
      for (const t of it.tools) ul.append(el("li", null, `${t.icon} ${t.text}`));
      d.append(ul);
    }
    return d.childNodes.length ? d : null;
  }
  if (it.role === "tool") {
    if (!it.text) return null;
    const d = el("details", "tool");
    const lines = it.text.split("\n").length;
    d.append(el("summary", null, `${it.name || "tool"} output · ${lines} line${lines === 1 ? "" : "s"}${it.truncated ? " (shortened)" : ""}`));
    d.append(el("pre", null, it.text));
    return d;
  }
  return null;
}

function reasoning(text, open) {
  const d = el("details", "reasoning");
  d.open = open;
  d.append(el("summary", null, "thinking"), el("div", null, text));
  return d;
}

function renderLive() {
  const box = $("live");
  const near = nearBottom();
  const l = S.live;
  if (!l || (!l.text && !l.reasoning)) { box.hidden = true; box.replaceChildren(); return; }
  box.hidden = false;
  box.replaceChildren();
  if (l.reasoning) {
    const r = l.reasoning.length > 1500 ? "…" + l.reasoning.slice(-1500) : l.reasoning;
    box.append(reasoning(r, !l.text));
  }
  if (l.text) { box.append(el("div", "label", "aig")); box.append(md(l.text)); }
  box.append(el("span", "cursor"));
  stick(near);
}

function addNotice(n) {
  if (!n || !n.text) return;
  const near = nearBottom();
  $("notices").append(el("div", "notice " + (n.level || "info"), n.text));
  stick(near);
}

// ── header / status ─────────────────────────────────────────────────────────
function renderHeader() {
  const i = S.info;
  if (!i) return;
  $("title").textContent = i.name || "Untitled";
  const st = S.status;
  $("subtitle").textContent = [i.machine, i.dir, st && st.model ? st.model : i.model, st && st.mode, st && st.context].filter(Boolean).join(" · ");
  document.title = (S.approval ? "⚠ " : "") + (i.name || "aig");
}

function renderStatus() {
  const st = S.status || { state: "idle" };
  const chip = $("state");
  const label = st.plan && st.state === "idle" ? "plan" : st.state;
  chip.textContent = st.activity && st.state === "tool" ? st.activity : label;
  chip.className = "chip" + (st.state === "approval" ? " approval" : st.state !== "idle" ? " busy" : "");
  const busy = st.state !== "idle";
  $("stop").hidden = !busy;
  $("queued").hidden = !st.queued;
  $("queued").textContent = st.queued ? "Queued: " + st.queued : "";
  $("stdin-toggle").hidden = !st.stdin;
  if (!st.stdin) setStdin(false);
  $("footer-line").textContent = busy ? "" : st.footer || "";
  renderHeader();
}

// ── approvals ───────────────────────────────────────────────────────────────
const verbs = { command: "Run", write: "Apply", tool: "Allow", sudo: "Run with sudo" };

function renderApproval() {
  const box = $("approval");
  const a = S.approval;
  renderHeader();
  if (!a) { box.hidden = true; box.replaceChildren(); return; }
  if (navigator.vibrate) navigator.vibrate(150);
  box.hidden = false;
  box.replaceChildren(el("div", "title", a.title || "Approval needed"));
  let cmd = null, pw = null;
  if (a.kind === "command") {
    cmd = el("textarea", "mono");
    cmd.value = a.command || "";
    cmd.rows = Math.min(8, Math.max(2, cmd.value.split("\n").length));
    cmd.spellcheck = false; cmd.autocapitalize = "off";
    box.append(cmd);
  } else if (a.command) {
    box.append(el("pre", null, a.command));
  }
  const local = S.public && (a.kind === "sudo" || (a.command && /\bsudo\b/.test(a.command)));
  if (local) box.append(el("div", "hint", "This needs sudo: approve it at the terminal or from your tailnet. From here you can only deny it."));
  if (a.kind === "sudo" && !local) {
    pw = el("input");
    pw.type = "password"; pw.autocomplete = "off"; pw.placeholder = "sudo password";
    box.append(pw);
  }
  if (a.diff) box.append(diffBlock(a.diff));
  if (a.detail) box.append(el("pre", null, a.detail));
  const buttons = el("div", "buttons");
  const answer = (decision) => {
    const f = { type: "approve", id: a.id, decision };
    if (cmd && decision === "yes") f.command = cmd.value.trim();
    if (pw && decision === "yes") f.password = pw.value;
    if (decision === "yes" && cmd && !f.command) return;
    if (send(f)) for (const b of buttons.querySelectorAll("button")) b.disabled = true;
  };
  const yes = el("button", null, verbs[a.kind] || "Approve");
  yes.onclick = () => answer("yes");
  const no = el("button", "danger", "Deny");
  no.onclick = () => answer("no");
  if (!local) buttons.append(yes);
  if (a.always && !S.public) { const al = el("button", "ghost", a.always); al.onclick = () => answer("always"); buttons.append(al); }
  buttons.append(no);
  box.append(buttons);
}

function diffBlock(diff) {
  const pre = el("pre", "diff");
  for (const line of diff.split("\n")) {
    const cls = line.startsWith("@@") ? "hunk" : line.startsWith("+") && !line.startsWith("+++") ? "add"
      : line.startsWith("-") && !line.startsWith("---") ? "del" : null;
    pre.append(el("span", cls, line + "\n"));
  }
  return pre;
}

// ── composer ────────────────────────────────────────────────────────────────
const input = $("input");
function grow() { input.style.height = "auto"; input.style.height = Math.min(input.scrollHeight, window.innerHeight * 0.35) + "px"; }
input.addEventListener("input", grow);
input.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); submit(); }
});
$("composer").addEventListener("submit", (e) => { e.preventDefault(); submit(); });
function submit() {
  const text = input.value;
  if (!text.trim() && !S.stdinMode) return;
  if (send(S.stdinMode ? { type: "stdin", text } : { type: "message", text })) {
    input.value = ""; grow();
  }
}
$("stop").onclick = () => send({ type: "cancel" });
function setStdin(on) {
  S.stdinMode = on;
  $("stdin-toggle").classList.toggle("on", on);
  input.placeholder = on ? "Line for the command's stdin…" : "Message aig…";
}
$("stdin-toggle").onclick = () => setStdin(!S.stdinMode);

$("pair-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const t = $("pair-token").value.trim();
  if (!t) return;
  if (S.public) S.pairCode = (t.match(/[#&]p=([A-Za-z0-9_-]+)/) || [null, t])[1];
  else localStorage.setItem("aig.token", t);
  $("pair-token").value = "";
  $("pair-error").textContent = "";
  connect();
});

// ── minimal, safe markdown ──────────────────────────────────────────────────
const blockStart = /^\s*(```|~~~|#{1,6}\s|[-*+]\s|\d+[.)]\s|>|\|)/;
const listItem = /^\s*([-*+]|\d+[.)])\s+/;
function md(src) {
  const frag = document.createDocumentFragment();
  const lines = src.split("\n");
  let i = 0;
  while (i < lines.length) {
    const l = lines[i];
    const fence = l.match(/^\s*(```+|~~~+)\s*([\w+#.-]*)/);
    if (fence) {
      const buf = [];
      i++;
      while (i < lines.length && !lines[i].trim().startsWith(fence[1])) buf.push(lines[i++]);
      i++;
      const pre = el("pre");
      pre.append(el("code", null, buf.join("\n")));
      frag.append(pre);
      continue;
    }
    if (!l.trim()) { i++; continue; }
    const h = l.match(/^(#{1,6})\s+(.*)/);
    if (h) { const e = el("h" + Math.min(h[1].length + 2, 6)); inline(e, h[2]); frag.append(e); i++; continue; }
    if (listItem.test(l)) {
      const list = el(/^\s*\d/.test(l) ? "ol" : "ul");
      while (i < lines.length && listItem.test(lines[i])) {
        const li = el("li"); inline(li, lines[i].replace(listItem, "")); list.append(li); i++;
      }
      frag.append(list);
      continue;
    }
    if (/^\s*>/.test(l)) {
      const q = el("blockquote"), buf = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) buf.push(lines[i++].replace(/^\s*>\s?/, ""));
      inline(q, buf.join("\n")); frag.append(q);
      continue;
    }
    if (/^\s*\|/.test(l)) {
      const buf = [];
      while (i < lines.length && /^\s*\|/.test(lines[i])) buf.push(lines[i++]);
      frag.append(el("pre", null, buf.join("\n")));
      continue;
    }
    const buf = [lines[i++]];
    while (i < lines.length && lines[i].trim() && !blockStart.test(lines[i])) buf.push(lines[i++]);
    const p = el("p"); inline(p, buf.join("\n")); frag.append(p);
  }
  return frag;
}
function inline(parent, text) {
  const re = /(`+)([\s\S]*?)\1|\*\*([^*]+)\*\*|__([^_]+)__|\*([^*\s][^*]*)\*/g;
  let last = 0, m;
  while ((m = re.exec(text))) {
    if (m.index > last) parent.append(text.slice(last, m.index));
    if (m[1]) parent.append(el("code", null, m[2]));
    else {
      const e = el(m[5] ? "em" : "strong");
      inline(e, m[3] || m[4] || m[5]); // nested `code`
      parent.append(e);
    }
    last = re.lastIndex;
  }
  if (last < text.length) parent.append(text.slice(last));
}

connect();
