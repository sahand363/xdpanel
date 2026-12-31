"use strict";
(function () {
  var $ = function (s, r) { return (r || document).querySelector(s); };
  var $$ = function (s, r) { return Array.prototype.slice.call((r || document).querySelectorAll(s)); };
  var lang = (function () { try { return localStorage.getItem("xd_lang") || "en"; } catch (e) { return "en"; } })();
  if (!T[lang]) lang = "en";
  var st = null, view = "overview", devTimer = null;

  function t(k, v) {
    var s = (T[lang] && T[lang][k]) || T.en[k] || k;
    if (v) Object.keys(v).forEach(function (n) { s = s.split("{" + n + "}").join(v[n]); });
    return s;
  }
  function applyLang() {
    var rtl = XD_LANGS.filter(function (l) { return l[0] === lang; })[0][3];
    document.documentElement.lang = lang;
    document.documentElement.dir = rtl ? "rtl" : "ltr";
    $$("[data-t]").forEach(function (n) { n.textContent = t(n.dataset.t); });
    $$(".xl").forEach(function (n) { n.set(lang, t("language"), t("search")); });
    if (st) render();
  }
  function mountLang() {
    $$(".lang-slot").forEach(function (slot) {
      XOLang.mount(slot, XD_LANGS, lang, function (c) {
        lang = c; try { localStorage.setItem("xd_lang", c); } catch (e) {}
        applyLang();
      }, t("language"));
    });
  }
  function esc(s) { return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) { return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]; }); }
  function fmtBytes(n) {
    n = +n || 0; var u = ["B", "KB", "MB", "GB", "TB"], i = 0;
    while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
    return (i ? n.toFixed(n < 10 ? 2 : 1) : n) + " " + u[i];
  }
  function toast(msg, bad) {
    var n = $("#toast"); n.textContent = msg; n.classList.remove("hidden");
    n.style.background = bad ? "var(--warn)" : "";
    clearTimeout(toast.t); toast.t = setTimeout(function () { n.classList.add("hidden"); }, bad ? 6000 : 2200);
  }
  function api(path, opts) {
    opts = opts || {};
    var h = { "X-XDP": "1" };
    var body = opts.body;
    if (body !== undefined && typeof body !== "string") { body = JSON.stringify(body); h["Content-Type"] = "application/json"; }
    return fetch("api/" + path, { method: opts.method || (body !== undefined ? "POST" : "GET"), headers: h, body: body, credentials: "same-origin" })
      .then(function (r) {
        if (r.status === 401 && path !== "login") { showLogin(); throw new Error(""); }
        var ct = r.headers.get("Content-Type") || "";
        return (ct.indexOf("json") >= 0 ? r.json() : r.text()).then(function (d) {
          if (!r.ok) { var e = new Error((d && d.error) || r.statusText); e.data = d; throw e; }
          return d;
        });
      });
  }
  function err(e) { if (e && e.message) toast(e.message, true); }
  function busy(btn, p) {
    if (btn) btn.disabled = true;
    return p.then(function (x) { if (btn) btn.disabled = false; return x; }, function (e) { if (btn) btn.disabled = false; throw e; });
  }

  // ---- login ----
  function showLogin() { $("#app").classList.add("hidden"); $("#login").classList.remove("hidden"); }
  $("#loginForm").onsubmit = function (e) {
    e.preventDefault();
    var f = e.target;
    api("login", { body: { user: f.user.value, pass: f.pass.value } }).then(function () {
      $("#loginErr").textContent = ""; start();
    }, function (x) { $("#loginErr").textContent = x.message; });
  };
  $("#logoutBtn").onclick = function () { api("logout", { body: {} }).then(showLogin, showLogin); };

  // ---- theme ----
  var modes = ["auto", "light", "dark"];
  $("#themeBtn").onclick = function () {
    var m = xoTheme.get().mode, i = (modes.indexOf(m) + 1) % modes.length;
    xoTheme.set({ mode: modes[i] }); toast(t("theme") + ": " + modes[i]);
  };

  // ---- tabs ----
  $$("#tabs button").forEach(function (b) { b.onclick = function () { go(b.dataset.view); }; });
  function go(v) {
    view = v;
    $$("#tabs button").forEach(function (b) { b.classList.toggle("active", b.dataset.view === v); });
    $$(".view").forEach(function (s) { s.classList.toggle("hidden", s.id !== "view-" + v); });
    if (v === "clients") loadClients();
    if (v === "settings") loadSettings();
    if (location.hash !== "#" + v) history.replaceState(null, "", "#" + v);
  }

  function start() {
    $("#login").classList.add("hidden"); $("#app").classList.remove("hidden");
    refresh().then(function () { var v = (location.hash || "#overview").slice(1); go($("#view-" + v) ? v : "overview"); });
  }
  function refresh() {
    return api("status").then(function (d) { st = d; render(); });
  }
  window.addEventListener("hashchange", function () { var v = location.hash.slice(1); if (v && v !== view && $("#view-" + v)) go(v); });
  setInterval(function () { if (!$("#app").classList.contains("hidden")) refresh().catch(function () {}); }, 15000);

  function render() {
    var d = st, x = d.xray, g = d.google;
    $("#panelVer").textContent = "v" + d.version;
    $("#coreDot").style.background = x.state === "active" ? "" : "var(--warn)";
    $("#oXray").textContent = x.installed ? (x.state === "active" ? t("active") : t("stopped")) : t("notInstalled");
    $("#oXraySub").textContent = x.version ? "Xray " + x.version : "";
    $("#oDrive").textContent = g.ready ? (g.lastTest && !g.lastTestOk ? t("failed") : t("ready")) : t("notSet");
    $("#oDriveSub").textContent = g.account || g.folderName || "";
    $("#oClients").textContent = d.clients;
    $("#oClientsSub").textContent = t("ofTotal", { a: d.active, b: d.clients });
    $("#oTraffic").textContent = fmtBytes(d.up + d.down);
    var s = d.sys || {}, sys = [];
    if (s.load) sys.push(t("load") + " " + s.load);
    if (s.memTotal) sys.push(t("memory") + " " + fmtBytes(s.memUsed) + " / " + fmtBytes(s.memTotal));
    if (s.uptime) sys.push(t("uptime") + " " + Math.floor(s.uptime / 86400) + "d");
    $("#oSys").textContent = sys.join(" · ");
    var need = !x.installed || !g.ready || d.clients === 0;
    $("#setupCard").classList.toggle("hidden", !need);
    $("#st1").style.textDecoration = x.installed ? "line-through" : "";
    $("#st2").style.textDecoration = g.ready ? "line-through" : "";
    $("#st3").style.textDecoration = d.clients ? "line-through" : "";
    // drive tab
    var f = $("#gClientForm");
    if (document.activeElement !== f.clientId) f.clientId.value = g.clientId || "";
    f.clientSecret.placeholder = g.hasSecret ? t("secretKept") : "";
    $("#gSignState").textContent = g.signedIn ? "✓ " + t("signedIn") + (g.account ? " · " + g.account : "") : t("notSigned");
    var rows = [[t("account"), g.account || "—"], [t("folder"), (g.folderName || "") + (g.folderId ? "  (" + g.folderId + ")" : "") || "—"],
      [t("lastTest"), g.lastTest ? g.lastTest + " · " + (g.lastTestOk ? t("ok") : t("failed")) : "—"]];
    $("#gInfo").innerHTML = rows.map(function (r) { return "<span>" + esc(r[0]) + "</span><span class='mono'>" + esc(r[1]) + "</span>"; }).join("");
  }

  // ---- Google ----
  $$(".ways button").forEach(function (b) {
    b.onclick = function () {
      $$(".ways button").forEach(function (x) { x.classList.toggle("on", x === b); });
      $$(".way").forEach(function (w) { w.classList.toggle("hidden", w.id !== "way-" + b.dataset.way); });
    };
  });
  $("#gClientForm").onsubmit = function (e) {
    e.preventDefault(); var f = e.target;
    busy(f.querySelector("button"), api("google/client", { body: { clientId: f.clientId.value, clientSecret: f.clientSecret.value } }))
      .then(function () { f.clientSecret.value = ""; toast(t("saved")); return refresh(); }).catch(err);
  };
  $("#openSignIn").onclick = function () {
    var w = window.open("about:blank", "_blank");
    api("google/authurl").then(function (d) { if (w) w.location = d.url; else location.href = d.url; }, function (e) { if (w) w.close(); err(e); });
  };
  function signedDone() { toast(t("done")); return refresh(); }
  $("#sendCode").onclick = function (e) {
    busy(e.target, api("google/code", { body: { pasted: $("#pastedAddr").value } })).then(function () { $("#pastedAddr").value = ""; return signedDone(); }).catch(err);
  };
  $("#sendTok").onclick = function (e) {
    busy(e.target, api("google/token", { body: { refreshToken: $("#rtok").value } })).then(function () { $("#rtok").value = ""; return signedDone(); }).catch(err);
  };
  function devShow(d) {
    $("#devBox").classList.remove("hidden");
    $("#devCode").textContent = d.userCode || "";
    $("#devLink").href = d.verifyUrl || "#";
    $("#devState").textContent = d.state === "waiting" ? t("waiting") : d.state === "done" ? "✓ " + t("done") : (d.error || "");
  }
  $("#devStart").onclick = function (e) {
    busy(e.target, api("google/device", { body: {} })).then(function (d) {
      devShow(d); clearInterval(devTimer);
      devTimer = setInterval(function () {
        api("google/device").then(function (d) {
          devShow(d);
          if (d.state !== "waiting") { clearInterval(devTimer); if (d.state === "done") signedDone(); }
        }).catch(function () {});
      }, 4000);
    }).catch(err);
  };
  $("#fNew").onclick = function (e) {
    busy(e.target, api("google/folder", { body: { name: $("#fName").value } })).then(signedDone).catch(err);
  };
  $("#fUse").onclick = function (e) {
    if (!$("#fId").value.trim()) return;
    busy(e.target, api("google/folder", { body: { folderId: $("#fId").value } })).then(signedDone).catch(function (x) { err(x); refresh(); });
  };
  $("#gTest").onclick = function (e) { busy(e.target, api("google/test", { body: {} })).then(signedDone).catch(function (x) { err(x); refresh(); }); };
  $("#gForget").onclick = function (e) {
    if (!confirm(t("forgetAsk"))) return;
    busy(e.target, api("google/forget", { body: {} })).then(signedDone).catch(err);
  };

  // ---- clients ----
  var clients = [];
  function loadClients() { return api("clients").then(function (l) { clients = l; drawClients(); }).catch(err); }
  function why(c) { return c.why === "quota" ? t("whyQuota") : c.why === "expired" ? t("whyExpired") : c.why === "off" ? t("whyOff") : ""; }
  function drawClients() {
    var box = $("#clientList");
    if (!clients.length) { box.innerHTML = "<div class='empty'>" + esc(t("noClients")) + "</div>"; return; }
    box.innerHTML = clients.map(function (c) {
      var used = c.up + c.down, q = c.quotaGb > 0 ? c.quotaGb * 1073741824 : 0;
      var pct = q ? Math.min(100, used / q * 100) : 0;
      return "<div class='cl' data-id='" + esc(c.id) + "'>" +
        "<div><div class='name'>" + esc(c.name) + "</div><div class='muted small'>" + esc(c.note || "") + "</div></div>" +
        "<div><div class='small'>" + esc(t("used")) + ": " + fmtBytes(used) + " / " + (q ? fmtBytes(q) : esc(t("unlimited"))) + "</div>" +
        (q ? "<div class='bar'><i style='width:" + pct.toFixed(1) + "%'></i></div>" : "") + "</div>" +
        "<div><span class='pill " + (c.active ? "" : "warn") + "'>" + esc(c.active ? t("on") : why(c)) + "</span>" +
        "<div class='muted small' dir='ltr' style='text-align:start'>" + esc(c.expire || t("never")) + "</div></div>" +
        "<div class='actions'><button class='btn small primary' data-a='cfg'>" + esc(t("config")) + "</button>" +
        "<button class='btn small' data-a='edit'>" + esc(t("edit")) + "</button></div></div>";
    }).join("");
    $$(".cl button", box).forEach(function (b) {
      b.onclick = function () {
        var id = b.closest(".cl").dataset.id, c = clients.filter(function (x) { return x.id === id; })[0];
        if (b.dataset.a === "cfg") showConfig(c); else editClient(c);
      };
    });
  }
  $("#addForm").onsubmit = function (e) {
    e.preventDefault(); var f = e.target;
    busy(f.querySelector("button"), api("clients", { body: { name: f.name.value, quotaGb: parseFloat(f.quotaGb.value) || 0, expire: f.expire.value, note: f.note.value } }))
      .then(function () { f.reset(); toast(t("done")); refresh(); return loadClients(); }).catch(err);
  };
  function modal(html) {
    $("#modalCard").innerHTML = html; $("#modal").classList.remove("hidden");
    $$("[data-close]", $("#modalCard")).forEach(function (b) { b.onclick = closeModal; });
  }
  function closeModal() { $("#modal").classList.add("hidden"); $("#modalCard").innerHTML = ""; }
  $("#modal").onclick = function (e) { if (e.target.id === "modal") closeModal(); };
  function copy(text) {
    (navigator.clipboard ? navigator.clipboard.writeText(text) : Promise.reject()).then(function () { toast(t("copied")); }, function () {
      var a = document.createElement("textarea"); a.value = text; document.body.appendChild(a); a.select();
      try { document.execCommand("copy"); toast(t("copied")); } catch (e) {} a.remove();
    });
  }
  function showConfig(c) {
    var base = "api/clients/" + encodeURIComponent(c.id);
    modal("<div class='row-between'><h3>" + esc(t("cfgTitle", { n: c.name })) + "</h3><button class='btn small ghost' data-close>" + esc(t("close")) + "</button></div>" +
      "<p class='muted small'>" + esc(t("cfgHow")) + "</p>" +
      "<div class='qrs'><div><div class='small muted'>" + esc(t("qrConfig")) + "</div><img id='qrCfg' alt=''><div id='qrCfgErr' class='err small'></div></div>" +
      "<div><div class='small muted'>" + esc(t("qrSub")) + "</div><img src='" + base + "/qr?what=sub&_=" + Date.now() + "' alt=''></div></div>" +
      "<label>" + esc(t("subLink")) + "<div class='copy'><input readonly value='" + esc(c.subUrl) + "'><button class='btn small' id='cpSub'>⧉</button></div></label>" +
      "<div class='actions' style='margin-top:.6rem'><button class='btn primary' id='cpCfg'>" + esc(t("copyCfg")) + "</button>" +
      "<a class='btn' href='" + base + "/config?dl=1'>" + esc(t("download")) + "</a>" +
      "<button class='btn ghost' id='newLink'>" + esc(t("newLink")) + "</button></div>");
    var img = $("#qrCfg");
    img.onerror = function () { img.remove(); $("#qrCfgErr").textContent = t("cfgBig"); };
    img.src = base + "/qr?what=config&_=" + Date.now();
    $("#cpSub").onclick = function () { copy(c.subUrl); };
    $("#cpCfg").onclick = function () { api("clients/" + encodeURIComponent(c.id) + "/config").then(function (d) { copy(typeof d === "string" ? d : JSON.stringify(d, null, 2)); }).catch(err); };
    $("#newLink").onclick = function () {
      if (!confirm(t("newLinkAsk"))) return;
      api("clients/" + encodeURIComponent(c.id) + "/newlink", { body: {} }).then(function () { closeModal(); return loadClients(); }).then(function () {
        showConfig(clients.filter(function (x) { return x.id === c.id; })[0]);
      }).catch(err);
    };
  }
  function editClient(c) {
    modal("<div class='row-between'><h3>" + esc(c.name) + "</h3><button class='btn small ghost' data-close>" + esc(t("close")) + "</button></div>" +
      "<form id='edForm' class='form'>" +
      "<label>" + esc(t("name")) + "<input name='name' value='" + esc(c.name) + "'></label>" +
      "<label>" + esc(t("quota")) + "<input name='quotaGb' dir='ltr' value='" + esc(c.quotaGb || "") + "'></label>" +
      "<label>" + esc(t("expire")) + "<input name='expire' type='date' dir='ltr' value='" + esc(c.expire || "") + "'></label>" +
      "<label>" + esc(t("note")) + "<input name='note' value='" + esc(c.note || "") + "'></label>" +
      "<label style='flex-direction:row;align-items:center;gap:.5rem'><input type='checkbox' name='enabled' style='width:auto'" + (c.enabled ? " checked" : "") + ">" + esc(t("enabled")) + "</label>" +
      "<button class='btn primary'>" + esc(t("save")) + "</button></form>" +
      "<div class='actions'><button class='btn' id='edReset'>" + esc(t("reset")) + "</button><button class='btn danger' id='edDel'>" + esc(t("del")) + "</button></div>");
    var p = "clients/" + encodeURIComponent(c.id);
    $("#edForm").onsubmit = function (e) {
      e.preventDefault(); var f = e.target;
      api(p, { method: "PUT", body: { name: f.name.value, quotaGb: parseFloat(f.quotaGb.value) || 0, expire: f.expire.value, note: f.note.value, enabled: f.enabled.checked } })
        .then(function () { closeModal(); toast(t("saved")); refresh(); return loadClients(); }).catch(err);
    };
    $("#edReset").onclick = function () {
      if (!confirm(t("resetAsk", { n: c.name }))) return;
      api(p + "/reset", { body: {} }).then(function () { closeModal(); return loadClients(); }).catch(err);
    };
    $("#edDel").onclick = function () {
      if (!confirm(t("delAsk", { n: c.name }))) return;
      api(p, { method: "DELETE" }).then(function () { closeModal(); refresh(); return loadClients(); }).catch(err);
    };
  }

  // ---- settings ----
  function kv(el, rows) { el.innerHTML = rows.map(function (r) { return "<span>" + esc(r[0]) + "</span><span class='mono'>" + esc(r[1]) + "</span>"; }).join(""); }
  function loadSettings() {
    api("settings").then(function (s) {
      var f = $("#setForm");
      Object.keys(s).forEach(function (k) { if (f[k] && (f[k].tagName === "INPUT" || f[k].tagName === "SELECT")) f[k].value = s[k] || ""; });
    }).catch(err);
    kv($("#xInfo"), [[t("current"), (st && st.xray.version) || "—"], [t("latest"), "…"]]);
    api("xray/latest").then(function (d) { kv($("#xInfo"), [[t("current"), d.current || "—"], [t("latest"), d.latest || d.error || "—"]]); }).catch(function () {});
    kv($("#pInfo"), [[t("current"), st ? st.version : "—"], [t("latest"), "…"]]);
    api("panel/latest").then(function (d) {
      kv($("#pInfo"), [[t("current"), d.current], [t("latest"), d.latest || d.error || "—"]]);
      $("#pUpdate").textContent = d.latest && d.latest === d.current ? t("upToDate") : t("update");
    }).catch(function () {});
    var pf = $("#passForm"); if (st) pf.user.value = st.user || "";
    $("#backupDl").href = "api/backup";
    loadLog("xray");
  }
  $("#setForm").onsubmit = function (e) {
    e.preventDefault(); var f = e.target, b = {};
    $$("input,select", f).forEach(function (i) { b[i.name] = i.value; });
    busy(f.querySelector("button"), api("settings", { body: b })).then(function () { toast(t("saved")); }).catch(err);
  };
  $("#newKeys").onclick = function (e) {
    if (!confirm(t("keysAsk"))) return;
    busy(e.target, api("settings/newkeys", { body: {} })).then(function () { toast(t("done")); }).catch(err);
  };
  $("#xInstall").onclick = function (e) {
    var log = $("#xLog"); log.classList.remove("hidden"); log.textContent = t("working");
    busy(e.target, api("xray/install", { body: { version: $("#xVer").value } })).then(function (d) {
      log.textContent = (d.log || []).join("\n"); toast(t("done")); refresh(); loadSettings();
    }, function (x) { log.textContent = ((x.data && x.data.log) || []).concat([x.message]).join("\n"); });
  };
  $("#xRestart").onclick = function (e) { busy(e.target, api("xray/restart", { body: {} })).then(function () { toast(t("done")); refresh(); }).catch(err); };
  $("#pUpdate").onclick = function (e) {
    e.target.textContent = t("updating");
    busy(e.target, api("panel/update", { body: {} })).then(function () { setTimeout(function () { location.reload(); }, 4000); }).catch(err);
  };
  $("#passForm").onsubmit = function (e) {
    e.preventDefault(); var f = e.target;
    busy(f.querySelector("button"), api("password", { body: { user: f.user.value, old: f.old.value, new: f.new.value } }))
      .then(function () { f.old.value = ""; f.new.value = ""; toast(t("saved")); }).catch(err);
  };
  $("#restoreFile").onchange = function (e) {
    var file = e.target.files[0]; e.target.value = "";
    if (!file || !confirm(t("restoreAsk"))) return;
    file.text().then(function (txt) { return api("restore", { body: txt }); }).then(function () {
      toast(t("done")); setTimeout(function () { location.reload(); }, 3000);
    }).catch(err);
  };
  $$("[data-log]").forEach(function (b) { b.onclick = function () { loadLog(b.dataset.log); }; });
  function loadLog(u) { api("logs?unit=" + u).then(function (d) { var l = $("#logBox"); l.textContent = d.log || "—"; l.scrollTop = l.scrollHeight; }).catch(function () {}); }

  // ---- boot ----
  mountLang(); applyLang();
  api("status").then(function (d) { st = d; start(); }, function () { showLogin(); });
})();
