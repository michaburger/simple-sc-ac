// Status page of simple-sc-ac. Reads the REST interfaces through /sc/api and /ac/api,
// GET only, and renders them. Every value is escaped before it goes into the page.
"use strict";

const REFRESH_MS = 10000;
let cfg = { sc: false, ac: false, version: "" };
let lastUpdate = 0;

const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const $ = (id) => document.getElementById(id);
const nsToDate = (ns) => (ns ? new Date(Number(ns) / 1e6) : null);
const two = (n) => String(n).padStart(2, "0");

function ago(ns) {
  const d = nsToDate(ns);
  if (!d || isNaN(d)) return '<span class="muted">never</span>';
  const s = Math.max(0, Math.round((Date.now() - d.getTime()) / 1000));
  if (s < 60) return s + " s ago";
  if (s < 3600) return Math.floor(s / 60) + " min ago";
  if (s < 86400) return Math.floor(s / 3600) + " h ago";
  return Math.floor(s / 86400) + " d ago";
}

function clock(ns) {
  const d = nsToDate(ns);
  if (!d || isNaN(d)) return "–";
  const today = new Date().toDateString() === d.toDateString();
  const t = two(d.getHours()) + ":" + two(d.getMinutes()) + ":" + two(d.getSeconds());
  return today ? t : d.getFullYear() + "-" + two(d.getMonth() + 1) + "-" + two(d.getDate()) + " " + t;
}

function hexBytes(h) {
  if (!h) return "";
  const s = String(h).toLowerCase().match(/.{1,2}/g) || [];
  return s.length > 24 ? s.slice(0, 24).join(" ") + " …" : s.join(" ");
}

function st(text, kind) {
  return '<span class="st' + (kind ? " " + kind : "") + '">' + esc(text) + "</span>";
}

function stateMark(state, connected) {
  if (connected === true) return st("Connected");
  switch (state) {
    case "pending": return st("Pending", "warn");
    case "disabled": return st("Disabled", "off");
    case "attached": return st("Attached");
    case "registered": return st("Registered", "off");
    case "detached": return st("Detached", "off");
    case "enabled": return st("Offline", "off");
    default: return st(state || "Offline", "off");
  }
}

function rows(tbody, list, cols, render) {
  const el = $(tbody);
  if (!Array.isArray(list) || list.length === 0) {
    el.innerHTML = '<tr class="empty"><td colspan="' + cols + '">None yet</td></tr>';
    return;
  }
  el.innerHTML = list.map(render).join("");
}

function tiles(id, list) {
  $(id).innerHTML = list.map((t) =>
    '<div class="tile' + (t.alert ? " alert" : "") + '"><div class="k">' + esc(t.k) + '</div><div class="v">' + t.v +
    '</div><div class="n">' + esc(t.n || "") + "</div></div>").join("");
}

async function get(path) {
  const r = await fetch(location.origin + "/" + path, { headers: { Accept: "application/json" }, cache: "no-store" });
  if (!r.ok) throw new Error(path + ": " + r.status);
  return r.json();
}

function best(receptions) {
  let snr = null, rssi = null;
  for (const r of receptions || []) {
    if (r.snr != null && (snr == null || r.snr > snr)) snr = r.snr;
    if (r.rssi != null && (rssi == null || r.rssi > rssi)) rssi = r.rssi;
  }
  return { snr, rssi };
}

const num = (v, unit) => (v == null ? '<span class="muted">–</span>' : esc(Number(v).toFixed(1)) + (unit ? " " + unit : ""));
const shortEui = (e) => (e ? "…" + String(e).slice(-5) : "");

// dropped shows the uplinks the SC dropped: end-point not attached / packet counter replay.
const dropped = (e) => (e.uplinksDroppedDetached || e.uplinksDroppedReplay ?
  st((e.uplinksDroppedDetached || 0) + " / " + (e.uplinksDroppedReplay || 0), "warn") : '<span class="muted">0 / 0</span>');

// epDiag explains an end-point that the SC does not hear or whose uplinks it drops. The
// advice is in the tooltip, docs/status-page.md has the table.
function epDiag(e) {
  const out = [];
  const note = (text, advice) => out.push('<span title="' + esc(advice) + '">' + esc(text) + "</span>");
  if (e.state === "attached" && e.attPrpAt && (!e.lastUplinkAt || e.attPrpAt > e.lastUplinkAt)) {
    note("No uplink since attPrp", "The base stations know the end-point since the attPrp, nothing arrived since. Check the EUI, key and short address in the device");
  }
  if (e.uplinksDroppedReplay) {
    note("Replay drops", "Old packet counters. If the device reset its counter: POST /api/endpoints/{eui}/reset-packet-counter");
  }
  if (e.uplinksDroppedDetached) note("Uplinks while not attached", "The device thinks it is attached. Detach it locally and attach it again");
  return out.join("<br>");
}

// bsDiag flags a base station whose reception values cannot be trusted. The advice is in
// the tooltip, docs/status-page.md has the table.
function bsDiag(b) {
  if (!b.eqSnrConstant) return "";
  return '<br><span title="' + esc("The last receptions from several end-points all carried the same eqSnr. Use snr and rssi for the link quality, and check the firmware of the base station") +
    '">' + st("eqSnr constant", "warn") + "</span>";
}

async function renderSC() {
  const [status, bs, ep, ul, dl, acs, usage] = await Promise.all([
    get("sc/api/status"), get("sc/api/basestations"), get("sc/api/endpoints"), get("sc/api/uplinks?limit=50"),
    get("sc/api/downlinks?limit=20"), get("sc/api/applicationcenters"), get("sc/api/usage?days=7")]);
  const bsl = bs || [], epl = ep || [], acl = acs || [], ull = ul || [], usl = usage || [];
  const acName = {};
  acl.forEach((a) => (acName[a.acEui] = a.name || a.acEui));
  const bsName = {};
  bsl.forEach((b) => (bsName[b.bsEui] = b.name || shortEui(b.bsEui)));

  $("sc-title").textContent = "Service Center";
  $("sc-ident").innerHTML = "SC EUI <code>" + esc(status.scEui) + "</code> · version " + esc(status.version);

  const today = new Date().toISOString().slice(0, 10);
  let upToday = 0, dlToday = 0;
  usl.filter((u) => u.day === today).forEach((u) => {
    upToday += (u.counters && u.counters.uplinks) || 0;
    dlToday += (u.counters && u.counters.downlinks_sent) || 0;
  });
  const bsConn = bsl.filter((b) => b.connected).length;
  const bsPending = bsl.filter((b) => b.state === "pending").length;
  const attached = epl.filter((e) => e.state === "attached").length;
  tiles("sc-tiles", [
    { k: "Base stations", v: bsConn + "<small> / " + bsl.length + "</small>", n: "connected" + (bsPending ? " · " + bsPending + " pending" : ""), alert: bsPending > 0 },
    { k: "End-points", v: attached + "<small> / " + epl.length + "</small>", n: "attached / known" +
      (status.uplinksDroppedUnknown ? " · " + status.uplinksDroppedUnknown + " uplinks of unknown EUIs" : ""), alert: status.uplinksDroppedUnknown > 0 },
    { k: "Application Centers", v: acl.filter((a) => a.connected).length + "<small> / " + acl.length + "</small>", n: "connected" },
    { k: "Uplinks today", v: esc(upToday), n: "UTC day, from the usage counters" },
    { k: "Downlinks today", v: esc(dlToday), n: "sent" },
  ]);

  $("sc-bs-count").textContent = bsl.length;
  rows("sc-bs", bsl, 9, (b) => {
    const ls = b.lastStatus || {};
    const pending = b.state === "pending";
    return "<tr><td>" + stateMark(b.state, b.connected) + '</td><td class="eui">' + esc(b.bsEui) + "</td><td>" + (esc(b.name) || '<span class="muted">–</span>') +
      "</td><td>" + esc(b.version) + "</td><td>" + esc([b.vendor, b.model].filter(Boolean).join(" ")) + "</td><td>" + esc(b.swVersion) +
      "</td><td>" + ago(b.lastSeenNs) + '</td><td class="num">' + (ls.dutyCycle != null ? esc(ls.dutyCycle) : "–") +
      '</td><td class="wrapok reason">' + (pending ? "Valid certificate, not accepted yet. Accept it with <code>POST /api/basestations/{eui}/accept</code>" : esc(ls.message || "")) +
      bsDiag(b) + "</td></tr>";
  });

  $("sc-ac-count").textContent = acl.length;
  rows("sc-ac", acl, 5, (a) => "<tr><td>" + stateMark(a.state, a.connected) + "</td><td>" + esc(a.name) + '</td><td class="eui">' + esc(a.acEui) +
    "</td><td>" + esc(a.version) + "</td><td>" + ago(a.lastSeenNs) + "</td></tr>");

  const sums = {};
  usl.forEach((u) => {
    const s = (sums[u.acEui] = sums[u.acEui] || { up: 0, del: 0, dl: 0, reg: 0 });
    const c = u.counters || {};
    s.up += c.uplinks || 0; s.del += c.uplinks_delivered || 0; s.dl += c.downlinks_sent || 0; s.reg += c.registrations || 0;
  });
  rows("sc-usage", Object.entries(sums), 5, ([eui, s]) => "<tr><td>" + esc(acName[eui] || eui) + '</td><td class="num">' + s.up +
    '</td><td class="num">' + s.del + '</td><td class="num">' + s.dl + '</td><td class="num">' + s.reg + "</td></tr>");

  $("sc-ep-count").textContent = epl.length;
  rows("sc-ep", epl, 11, (e) => "<tr><td>" + stateMark(e.state) + '</td><td class="eui">' + esc(e.epEui) + "</td><td>" +
    esc(e.ownerAc ? acName[e.ownerAc] || e.ownerAc : "local") + '</td><td class="mono">' +
    (e.shAddr ? esc(e.shAddr) : "–") + "</td><td>" + esc(String(e.class || "").toUpperCase()) +
    '</td><td class="num">' + (e.attachCnt >= 0 ? esc(e.attachCnt) : "–") + '</td><td class="num">' + (e.lastPacketCnt >= 0 ? esc(e.lastPacketCnt) : "–") +
    "</td><td>" + esc(bsName[e.attachedVia] || e.attachedVia || "") + "</td><td>" + ago(e.lastUplinkAt) +
    '</td><td class="num">' + dropped(e) + '</td><td class="wrapok reason">' + epDiag(e) + "</td></tr>");

  rows("sc-ul", ull, 8, (u) => {
    const b = best(u.receptions);
    return '<tr><td class="mono">' + clock(u.rxTime) + '</td><td class="eui">' + esc(u.epEui) + '</td><td class="num">' + esc(u.packetCnt) +
      '</td><td class="num">' + (u.receptions || []).length + '</td><td class="num">' + num(b.snr, "dB") + '</td><td class="num">' + num(b.rssi, "dBm") +
      "</td><td>" + esc((u.receptions || []).map((r) => bsName[r.bsEui] || r.bsEui).join(", ")) + '</td><td class="mono muted">' + esc(hexBytes(u.userData)) + "</td></tr>";
  });

  rows("sc-dl", dl || [], 4, (d) => '<tr><td class="mono">' + clock(d.createdNs) + '</td><td class="eui">' + esc(d.epEui) + "</td><td>" +
    st(d.state, d.state === "sent" ? "" : d.state === "queued" ? "warn" : "off") + '</td><td class="mono muted">' +
    esc(d.state === "failed" ? "error " + d.errorCode + ": " + d.error : d.result ? JSON.stringify(d.result) : "") + "</td></tr>");
}

async function renderAC() {
  const [status, scs, ep, ul, dl] = await Promise.all([
    get("ac/api/status"), get("ac/api/servicecenters"), get("ac/api/endpoints"), get("ac/api/uplinks?limit=50"), get("ac/api/downlinks?limit=20")]);
  const scl = scs || [], epl = ep || [], ull = ul || [], dll = dl || [];
  $("ac-title").textContent = "Application Center";
  $("ac-ident").innerHTML = "AC EUI <code>" + esc(status.acEui) + "</code> · version " + esc(status.version);
  const waiting = dll.filter((d) => d.state === "held" || d.state === "queued").length;
  const registered = epl.filter((e) => (e.registrations || []).some((r) => r.state === "registered")).length;
  tiles("ac-tiles", [
    { k: "Service Centers", v: scl.filter((s) => s.connected).length + "<small> / " + scl.length + "</small>", n: "connected", alert: scl.some((s) => !s.connected) },
    { k: "End-points", v: esc(epl.length), n: registered + " registered at a Service Center" },
    { k: "Latest uplink", v: '<span class="sm">' + (ull.length ? ago(ull[0].rxTime) : "–") + "</span>", n: ull.length ? ull[0].epEui : "" },
    { k: "Downlinks waiting", v: esc(waiting), n: "held or queued", alert: waiting > 0 },
    { k: "Decoded", v: esc(ull.filter((u) => u.values).length) + "<small> / " + ull.length + "</small>", n: "of the latest uplinks" },
  ]);

  $("ac-sc-count").textContent = scl.length;
  rows("ac-sc", scl, 5, (s) => "<tr><td>" + stateMark("", s.connected) + "</td><td>" + esc(s.name) + '</td><td class="mono">' + esc(s.address) +
    '</td><td class="eui">' + esc(s.scEui) + "</td><td>" + esc(s.version || "") + "</td></tr>");

  $("ac-ep-count").textContent = epl.length;
  rows("ac-ep", epl, 5, (e) => '<tr><td class="eui">' + esc(e.epEui) + "</td><td>" + esc(String(e.class || "").toUpperCase()) + "</td><td>" + esc(e.source) +
    "</td><td>" + (e.decoder ? esc(e.decoder.toUpperCase()) : e.blueprint ? "blueprint " + esc(e.blueprint) : '<span class="muted">–</span>') + '</td><td class="wrapok">' +
    (e.registrations || []).map((r) => esc(r.serviceCenter) + " " + st(r.state, r.state === "registered" ? "" : "warn")).join(" · ") + "</td></tr>");

  rows("ac-ul", ull, 8, (u) => {
    const b = best(u.baseStations);
    let dec = '<span class="muted">–</span>';
    if (u.values) dec = Object.entries(u.values).map(([k, v]) => esc(k) + " <b>" + esc(typeof v === "object" ? JSON.stringify(v) : v) + "</b>").join(" · ");
    else if (u.decodeError) dec = '<span class="reason">' + esc(u.decodeError) + "</span>";
    return '<tr><td class="mono">' + clock(u.rxTime) + '</td><td class="eui">' + esc(u.epEui) + "</td><td>" + esc(u.serviceCenter) + '</td><td class="num">' +
      esc(u.packetCnt) + '</td><td class="num">' + (u.baseStations || []).length + '</td><td class="num">' + num(b.snr, "dB") +
      '</td><td class="mono muted">' + esc(hexBytes(u.userData)) + '</td><td class="dec wrapok">' + dec + "</td></tr>";
  });

  rows("ac-dl", dll, 6, (d) => '<tr><td class="mono">' + clock(d.createdNs) + '</td><td class="eui">' + esc(d.epEui) + '</td><td class="num">' + esc(d.queId) +
    "</td><td>" + st(d.state, d.state === "sent" ? "" : d.state === "held" || d.state === "queued" ? "warn" : "off") + "</td><td>" + esc(d.serviceCenter) +
    '</td><td class="mono">' + esc(((d.request && d.request.userData) || []).map(hexBytes).join(" | ")) + "</td></tr>");
}

function view() {
  const want = location.hash === "#ac" ? "ac" : "sc";
  const v = cfg[want] ? want : cfg.sc ? "sc" : cfg.ac ? "ac" : "";
  document.querySelectorAll(".view").forEach((e) => (e.hidden = e.id !== "view-" + v));
  document.querySelectorAll("nav a").forEach((a) => {
    a.hidden = !cfg[a.dataset.view];
    if (a.dataset.view === v) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
  $("none").hidden = v !== "";
  return v;
}

function showError(v, err) {
  const id = v + "-ident";
  if ($(id)) $(id).innerHTML = '<span class="err">Not reachable: ' + esc(err.message) + "</span>";
}

async function refresh() {
  const v = view();
  try {
    if (v === "sc") await renderSC();
    if (v === "ac") await renderAC();
    lastUpdate = Date.now();
  } catch (err) {
    showError(v, err);
  }
}

function tick() {
  const s = lastUpdate ? Math.round((Date.now() - lastUpdate) / 1000) + " s ago" : "–";
  document.querySelectorAll(".updated").forEach((e) => (e.textContent = "Updated " + s + " · every " + REFRESH_MS / 1000 + " s"));
}

async function main() {
  try {
    cfg = await get("config.json");
  } catch (err) {
    cfg = { sc: true, ac: true, version: "" };
  }
  if (cfg.version) $("version").textContent = "simple-sc-ac " + cfg.version + " · Apache-2.0";
  addEventListener("hashchange", refresh);
  await refresh();
  setInterval(refresh, REFRESH_MS);
  setInterval(tick, 1000);
}

main();
