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
};
const want = () => sessionStorage.getItem("aig.attach"); // aig session id to (re)attach

// The pairing link carries the token in the fragment (never sent to the
// server); keep it and remove it from the address bar.
(function takeToken() {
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

// ── connection ──────────────────────────────────────────────────────────────
function connect() {
  const token = localStorage.getItem("aig.token");
  if (!token) { show("pair"); return; }
  const ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/ws/client");
  S.ws = ws;
  ws.onopen = () => ws.send(JSON.stringify({ type: "auth", token }));
  ws.onmessage = (ev) => {
    let f;
    try { f = JSON.parse(ev.data); } catch { return; }
    handle(f);
  };
  ws.onclose = () => {
    if (S.ws !== ws) return;
    S.ws = null;
    if (!S.authed && !localStorage.getItem("aig.token")) return;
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
        S.ws = null;
        $("pair-error").textContent = "The relay refused this token.";
        show("pair");
      } else banner(f.error);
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
  if (a.kind === "sudo") {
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
  buttons.append(yes);
  if (a.always) { const al = el("button", "ghost", a.always); al.onclick = () => answer("always"); buttons.append(al); }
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
  localStorage.setItem("aig.token", t);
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
