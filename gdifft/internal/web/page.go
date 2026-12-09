package web

import "text/template"

const pageSource = `<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
  :root {
    --barh: 57px;
    --radius: 12px;
    --mono: ui-monospace, SFMono-Regular, Menlo, monospace;
    --sans: system-ui, -apple-system, "Segoe UI", sans-serif;
  }
  body.theme-dracula {
    --bg: #13131b; --panel: #1b1b26; --panel2: #17171f; --border: #2b2b3c;
    --fg: #e9e9f5; --muted: #8f92a8;
    --accent: #a78bfa; --accent-dim: rgba(167, 139, 250, .16);
    --add: #4ade80; --del: #fb7185; --mod: #fbbf24; --error: #fb7185;
    --code-bg: #0f0f17;
    --shadow: 0 1px 2px rgba(0,0,0,.4), 0 10px 28px rgba(0,0,0,.28);
    --track: #262633;
  }
  body.theme-alucard {
    --bg: #f6f2e9; --panel: #ffffff; --panel2: #fbf8f1; --border: #e6dfcb;
    --fg: #2b2619; --muted: #6f6a58;
    --accent: #644ac9; --accent-dim: rgba(100, 74, 201, .13);
    --add: #14710a; --del: #cb3a2a; --mod: #846e15; --error: #cb3a2a;
    --code-bg: #fffdf6;
    --shadow: 0 1px 2px rgba(90,70,20,.08), 0 10px 28px rgba(90,70,20,.10);
    --track: #e9e2d0;
  }
  * { box-sizing: border-box; }
  html { scroll-behavior: smooth; }
  body {
    margin: 0; background: var(--bg); color: var(--fg);
    font: 14px/1.5 var(--sans);
  }
  :focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; border-radius: 6px; }

  .bar {
    position: sticky; top: 0; z-index: 20;
    display: flex; align-items: center; gap: 14px; flex-wrap: wrap;
    padding: 10px 18px;
    background: color-mix(in srgb, var(--bg) 82%, transparent);
    backdrop-filter: blur(14px); -webkit-backdrop-filter: blur(14px);
    border-bottom: 1px solid var(--border);
  }
  .brand { display: flex; align-items: center; gap: 9px; font: 700 15px var(--sans); letter-spacing: -.01em; white-space: nowrap; }
  .logo {
    width: 26px; height: 26px; border-radius: 8px; display: grid; place-items: center;
    background: var(--accent); color: #12101c;
    font: 700 12px var(--mono);
    box-shadow: 0 0 0 1px rgba(0,0,0,.15) inset;
  }
  .bar-form { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .bar label {
    display: flex; align-items: center; gap: 6px; white-space: nowrap;
    color: var(--muted); font-size: 10.5px; font-weight: 700;
    text-transform: uppercase; letter-spacing: .07em;
  }
  .bar select, .bar input {
    appearance: none; -webkit-appearance: none;
    font: 12.5px var(--mono); color: var(--fg);
    background: var(--panel); border: 1px solid var(--border); border-radius: 8px;
    padding: 6px 10px; cursor: pointer;
  }
  .bar select {
    padding-right: 26px;
    background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='10' height='6' viewBox='0 0 10 6'%3E%3Cpath d='M1 1l4 4 4-4' fill='none' stroke='%238f92a8' stroke-width='1.6' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
    background-repeat: no-repeat; background-position: right 9px center;
  }
  .bar select:hover, .bar input:hover { border-color: var(--accent); }
  .bar select:focus, .bar input:focus { outline: none; border-color: var(--accent); box-shadow: 0 0 0 3px var(--accent-dim); }
  .bar select[name="rev"], .bar select[name="rev2"] { max-width: 38ch; }
  .switch-btn {
    align-self: center; width: 28px; height: 28px; flex: 0 0 auto;
    display: grid; place-items: center; cursor: pointer;
    background: var(--panel); border: 1px solid var(--border); border-radius: 8px;
    color: var(--muted); font-size: 15px; line-height: 1;
    transition: all .15s ease;
  }
  .switch-btn:hover { border-color: var(--accent); color: var(--fg); }
  .bar input[name="width"], .bar input[name="context"] { width: 62px; cursor: text; }
  .bar .unit { color: var(--muted); font-size: 11px; font-weight: 600; letter-spacing: 0; text-transform: none; }
  .review-box {
    flex: 0 0 auto;
    padding: 12px 14px 11px; border-bottom: 1px solid var(--border);
    background: var(--panel2);
  }
  .review-head { font-size: 10.5px; font-weight: 700; text-transform: uppercase; letter-spacing: .09em; color: var(--muted); margin-bottom: 8px; }
  .review-row { display: flex; align-items: center; gap: 10px; }
  .progress-text { font-size: 12px; font-weight: 600; color: var(--fg); font-variant-numeric: tabular-nums; white-space: nowrap; }
  .progress-track { flex: 1; height: 6px; border-radius: 999px; background: var(--track); overflow: hidden; }
  .progress-fill { display: block; height: 100%; width: 0; background: var(--add); border-radius: 999px; transition: width .25s ease; }

  .layout { display: grid; grid-template-columns: 272px minmax(0, 1fr); align-items: start; }
  .side {
    position: sticky; top: var(--barh); height: calc(100vh - var(--barh));
    display: flex; flex-direction: column; overflow: hidden;
    border-right: 1px solid var(--border);
    background: var(--panel2);
  }
  .side-sections { flex: 1 1 auto; min-height: 0; display: flex; flex-direction: column; }
  .files-sec { flex: 0 0 65%; min-height: 0; display: flex; flex-direction: column; }
  .commits-sec { flex: 1 1 35%; min-height: 0; display: flex; flex-direction: column; }
  .files, .commits { flex: 1 1 auto; min-height: 0; overflow-y: auto; padding-bottom: 10px; }
  .side.no-files .files-sec { display: none; }
  .side.no-files .commits-sec { flex: 1 1 auto; }
  .side.no-files .commits-head { border-top: none; margin-top: 0; }
  .side-head {
    flex: 0 0 auto;
    padding: 12px 16px 8px; font-size: 10.5px; font-weight: 700;
    text-transform: uppercase; letter-spacing: .09em; color: var(--muted);
  }

  .side a.commit {
    display: flex; align-items: center; gap: 9px; margin: 2px 8px;
    padding: 7px 10px; border-radius: 9px; color: var(--fg); text-decoration: none;
    font-size: 12.5px; transition: background .12s ease;
  }
  .side a.commit:hover { background: var(--accent-dim); }
  .side a.commit.cur { background: var(--accent-dim); font-weight: 600; box-shadow: inset 2px 0 0 var(--accent); }
  .side a.commit.done { opacity: .55; }
  .side a.commit.done::after { content: "\2713"; margin-left: auto; color: var(--add); font-weight: 700; }
  .side a.commit .hash { font: 600 11px var(--mono); color: var(--accent); background: var(--accent-dim); border-radius: 5px; padding: 2px 5px; flex: 0 0 auto; }
  .side a.commit .subj { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

  .msgs { margin: 0 0 16px; padding-bottom: 16px; border-bottom: 1px solid var(--border); }
  .msgs::before { content: "Messages"; display: block; margin-bottom: 10px; font-size: 10.5px; font-weight: 700; text-transform: uppercase; letter-spacing: .09em; color: var(--muted); }
  .msg { font-size: 13px; line-height: 1.55; overflow-wrap: anywhere; white-space: pre-wrap; margin-bottom: 12px; color: var(--fg); border-left: 3px solid var(--accent); padding-left: 12px; }
  .msg:last-child { margin-bottom: 0; }

  .files .dir { display: block; padding: 8px 16px 3px; color: var(--muted); font-size: 11px; font-weight: 700; letter-spacing: .02em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .files-count { font-size: 10px; font-weight: 700; color: var(--accent); background: var(--accent-dim); border-radius: 999px; padding: 1px 7px; letter-spacing: 0; vertical-align: 1px; }
  .commits-head { border-top: 1px solid var(--border); padding-top: 12px; }
  .files a { display: flex; align-items: center; gap: 8px; margin: 2px 8px; padding: 6px 10px; border-radius: 8px; color: var(--fg); text-decoration: none; font: 12.5px var(--mono); transition: background .12s ease; }
  .files a:hover { background: var(--accent-dim); }
  .files a.done { opacity: .5; }
  .files a.done::after { content: "\2713"; margin-left: auto; color: var(--add); }
  .files a .fname { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .files a .fcount { font-size: 11px; color: var(--muted); font-variant-numeric: tabular-nums; white-space: nowrap; flex: 0 0 auto; }
  .files a .fcount .add { color: var(--add); font-weight: 700; }
  .files a .fcount .del { color: var(--del); font-weight: 700; }
  .tip {
    position: fixed; z-index: 100; pointer-events: none; display: none;
    background: var(--panel); border: 1px solid var(--border); border-radius: 6px;
    padding: 5px 10px; font: 12px var(--mono); color: var(--fg);
    box-shadow: var(--shadow); max-width: 70vw; white-space: pre-wrap; overflow-wrap: anywhere;
  }
  .st { font-size: 10px; font-weight: 800; border-radius: 5px; padding: 1px 6px; flex: 0 0 auto; letter-spacing: .03em; }
  .stA { color: var(--add); background: color-mix(in srgb, var(--add) 15%, transparent); }
  .stD { color: var(--del); background: color-mix(in srgb, var(--del) 15%, transparent); }
  .stM { color: var(--mod); background: color-mix(in srgb, var(--mod) 15%, transparent); }
  .stT { color: var(--muted); background: color-mix(in srgb, var(--muted) 15%, transparent); }

  .main { min-width: 0; padding: 0 22px 48px; }
  .main h1 { font: 700 21px/1.25 var(--sans); letter-spacing: -.02em; margin: 22px 0 12px; }

  .stats { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin: 0 0 6px; }
  .stat-chip { display: inline-flex; align-items: center; gap: 6px; background: var(--panel); border: 1px solid var(--border); border-radius: 999px; padding: 4px 13px; font-size: 12px; font-weight: 600; color: var(--fg); }
  .stat-chip.add { color: var(--add); }
  .stat-chip.del { color: var(--del); }
  .stat-chip.muted { color: var(--muted); font-weight: 500; }
  .stat-chip .co { color: var(--accent); }
  .stat-chip .add { color: var(--add); }
  .stat-chip .del { color: var(--del); }
  .stat-chip[data-owner] { cursor: pointer; }
  .stat-chip.active { border-color: var(--accent); background: var(--accent-dim); }

  .file-sec {
    margin: 22px 0 10px; border: 1px solid var(--border); border-radius: var(--radius);
    background: var(--code-bg); box-shadow: var(--shadow);
  }
  .file-sec h2 {
    position: sticky; top: var(--barh); z-index: 10;
    display: flex; align-items: center; gap: 12px; flex-wrap: wrap;
    font: 600 13.5px var(--sans); margin: 0; padding: 9px 14px;
    background: var(--panel); border-bottom: 1px solid var(--border);
    border-radius: 11px 11px 0 0;
    scroll-margin-top: calc(var(--barh) + 70px);
  }
  .file-sec h2.stuck { border-radius: 0; }
  .file-sec:has(.wrap.collapsed) h2 { position: static; border-bottom: none; border-radius: calc(var(--radius) - 1px); }
  .file-sec h2 .path { font: 600 13px var(--mono); color: var(--fg); word-break: break-all; }
  .file-sec h2 .cnt { font-size: 12px; color: var(--muted); font-variant-numeric: tabular-nums; }
  .file-sec h2 .cnt .add { color: var(--add); font-weight: 700; }
  .file-sec h2 .cnt .del { color: var(--del); font-weight: 700; }
  .file-sec h2 .cnt .add::after { content: " "; }
  .file-sec h2.done .rev { color: var(--add); border-color: color-mix(in srgb, var(--add) 45%, transparent); background: color-mix(in srgb, var(--add) 12%, transparent); }
  .file-sec h2.done .rev::before { content: "\2713 "; }
  .file-sec h2.done .path, .file-sec h2.done .cnt { opacity: .55; }
  .file-sec .error-line { border-left: none; border-radius: 0; margin: 0; }
  .file-sec:has(> h2:only-child) h2 { position: static; border-bottom: none; border-radius: calc(var(--radius) - 1px); }
  .main .dir { padding: 18px 4px 4px; color: var(--muted); font: 700 11px var(--sans); letter-spacing: .07em; text-transform: uppercase; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .pending-line { padding: 20px 16px; color: var(--muted); font: 12px var(--mono); }
  .wrap { display: grid; grid-template-rows: 1fr; transition: grid-template-rows .3s ease, opacity .3s ease; }
  .wrap.collapsed { grid-template-rows: 0fr; opacity: 0; }
  .wrap-inner { min-height: 0; overflow: hidden; }
  .wrap-inner pre.term { overflow-x: auto; }

  .rev { font: 600 11px var(--sans); color: var(--muted); text-decoration: none; background: var(--bg); border: 1px solid var(--border); border-radius: 999px; padding: 4px 13px; margin-left: auto; transition: all .15s ease; }
  .rev:hover { color: var(--fg); border-color: var(--accent); }

  pre.term {
    margin: 0; padding: 14px 16px; max-width: 100%;
    overflow-x: auto; background: transparent;
    font: 12.5px/1.55 var(--mono); color: var(--fg);
  }
  .error-card { margin: 4px 0 12px; border: 1px solid color-mix(in srgb, var(--error) 40%, transparent); background: color-mix(in srgb, var(--error) 10%, transparent); color: var(--error); border-radius: var(--radius); padding: 14px 16px; font-size: 13px; white-space: pre-wrap; overflow-wrap: anywhere; }
  .error-line { border-left: 3px solid var(--error); background: color-mix(in srgb, var(--error) 8%, transparent); color: var(--error); border-radius: 6px; padding: 10px 12px; font-size: 12.5px; white-space: pre-wrap; overflow-wrap: anywhere; margin-bottom: 8px; }
  .empty-card { margin: 10px 0 12px; border: 1px dashed var(--border); border-radius: var(--radius); padding: 52px 24px; text-align: center; color: var(--muted); }
  .empty-card p { margin: 10px 0 0; font-size: 13.5px; }
  .empty-icon { display: block; font-size: 30px; color: var(--add); }

  .files::-webkit-scrollbar, .commits::-webkit-scrollbar, .main::-webkit-scrollbar, pre.term::-webkit-scrollbar { width: 10px; height: 10px; }
  .files::-webkit-scrollbar-thumb, .commits::-webkit-scrollbar-thumb, .main::-webkit-scrollbar-thumb, pre.term::-webkit-scrollbar-thumb { background: var(--border); border-radius: 999px; border: 2px solid transparent; background-clip: content-box; }
  .files::-webkit-scrollbar-track, .commits::-webkit-scrollbar-track, pre.term::-webkit-scrollbar-track { background: transparent; }

  @media (max-width: 980px) {
    .layout { grid-template-columns: 230px minmax(0, 1fr); }
    .side .files-sec { display: none; }
  }
</style>
<body class="theme-{{.Theme}}">
<header class="bar">
  <div class="brand"><span class="logo">&gt;_</span><span>gdifft</span></div>
  <form class="bar-form" method="get">
    <label>from <select name="rev" onchange="this.form.submit()">{{.RevOpts}}</select></label>
    <button type="button" class="switch-btn" title="Switch sides">&#8646;</button>
    <label>to <select name="rev2" onchange="this.form.submit()">{{.Rev2Opts}}</select></label>
    <label>theme <select name="theme" onchange="this.form.submit()">{{.ThemeOpts}}</select></label>
    <label>syntax <select name="syntax-highlight" onchange="this.form.submit()">{{.SyntaxOpts}}</select></label>
    <label>context <input name="context" type="number" step="1" value="{{.Context}}" onchange="this.form.submit()"> <span class="unit">ln</span></label>
    <label>width <input name="width" type="number" min="{{.WidthMin}}" max="{{.WidthMax}}" step="10" value="{{.Width}}" onchange="this.form.submit()"> <span class="unit">ch</span></label>
  </form>
</header>
<div class="layout">
  <nav class="side" aria-label="Files and commits">
    <div class="review-box" id="progress">
      <div class="review-head">Review</div>
      <div class="review-row">
        <span class="progress-text"></span>
        <span class="progress-track"><span class="progress-fill"></span></span>
      </div>
    </div>
    <div class="side-sections">
      <div class="files-sec">
        <div class="side-head files-head">Files <span class="files-count">{{.FileCount}}</span></div>
        <div class="files">{{.FileTree}}</div>
      </div>
      <div class="commits-sec">
        <div class="side-head commits-head">Commits</div>
        <div class="commits">{{.Sidebar}}</div>
      </div>
    </div>
  </nav>
  <main class="main">
    <h1>{{.Title}}</h1>
    {{.Msgs}}
    {{.Body}}
  </main>
</div>
<script>
(function () {
  function setBarH() {
    var bar = document.querySelector(".bar");
    if (bar) {
      document.documentElement.style.setProperty("--barh", bar.offsetHeight + "px");
    }
  }
  setBarH();
  window.addEventListener("resize", setBarH);

  function updateStuck() {
    var barh = parseFloat(getComputedStyle(document.documentElement).getPropertyValue("--barh")) || 90;
    var heads = document.querySelectorAll(".file-sec h2");
    for (var i = 0; i < heads.length; i++) {
      var h = heads[i];
      var r = h.getBoundingClientRect();
      h.classList.toggle("stuck", r.top <= barh + 1 && h.closest(".file-sec").getBoundingClientRect().bottom > barh + 20);
    }
  }
  window.addEventListener("scroll", updateStuck, { passive: true });
  updateStuck();

  var tip = document.createElement("div");
  tip.className = "tip";
  document.body.appendChild(tip);
  var tipTarget = null;
  function showTip(el) {
    tip.textContent = el.getAttribute("data-tip");
    tip.style.display = "block";
    var r = el.getBoundingClientRect();
    var tw = tip.offsetWidth, th = tip.offsetHeight;
    var left = Math.max(8, Math.min(r.left, window.innerWidth - tw - 8));
    var top = r.bottom + 6;
    if (top + th > window.innerHeight - 8) { top = r.top - th - 6; }
    tip.style.left = left + "px";
    tip.style.top = top + "px";
  }
  function hideTip() { tip.style.display = "none"; }
  document.addEventListener("mouseover", function (e) {
    var el = e.target.closest ? e.target.closest("[data-tip]") : null;
    if (el === tipTarget) { return; }
    tipTarget = el;
    if (el) { showTip(el); } else { hideTip(); }
  });
  document.addEventListener("scroll", hideTip, true);

  function updateProgress() {
    var el = document.getElementById("progress");
    if (!el) { return; }
    var links = document.querySelectorAll("a.rev");
    var total = links.length, done = 0;
    for (var i = 0; i < total; i++) {
      if (links[i].textContent.trim() === "unreview") { done++; }
    }
    var side = document.querySelector(".side");
    if (total === 0) {
      el.style.display = "none";
      if (side) { side.classList.add("no-files"); }
      return;
    }
    el.style.display = "";
    if (side) { side.classList.remove("no-files"); }
    el.querySelector(".progress-text").textContent = done + " / " + total + " reviewed";
    el.querySelector(".progress-fill").style.width = (done / total * 100) + "%";
  }

  function loadDiff(wrap) {
    var sec = wrap.closest(".file-sec");
    var url = sec ? sec.getAttribute("data-diff") : null;
    if (!url) { return; }
    fetch(url)
      .then(function (r) { return r.text(); })
      .then(function (html) {
        if (!wrap.isConnected) { return; }
        wrap.outerHTML = html;
      });
  }

  function loadDiffSection(sec) {
    var url = sec.getAttribute("data-diff");
    if (!url) { return; }
    fetch(url)
      .then(function (r) { return r.text(); })
      .then(function (html) {
        if (!sec.isConnected) { return; }
        sec.insertAdjacentHTML("beforeend", html);
      });
  }

  var observer = new IntersectionObserver(function (entries) {
    entries.forEach(function (entry) {
      if (!entry.isIntersecting) { return; }
      var wrap = entry.target;
      observer.unobserve(wrap);
      if (wrap.isConnected) { loadDiff(wrap); }
    });
  }, { rootMargin: "400px" });
  document.querySelectorAll(".wrap.pending").forEach(function (w) { observer.observe(w); });

  document.addEventListener("click", function (e) {
    var btn = e.target.closest(".switch-btn");
    if (btn) {
      var form = btn.closest("form");
      var rev = form.elements["rev"], rev2 = form.elements["rev2"];
      var t = rev.value; rev.value = rev2.value; rev2.value = t;
      form.submit();
      return;
    }
    var a = e.target.closest("a.rev");
    if (!a) { return; }
    e.preventDefault();
    fetch(a.href + "&js=1")
      .then(function (r) { return r.json(); })
      .then(function (j) {
        var head = a.parentElement;
        var done = head.classList.toggle("done");
        var sec = head.closest(".file-sec");
        var wrap = sec ? sec.querySelector(".wrap") : null;
        if (done) {
          // reviewed sections never render their diff
          if (wrap) { wrap.remove(); }
        } else if (wrap && wrap.classList.contains("pending")) {
          loadDiff(wrap);
        } else if (wrap) {
          wrap.classList.remove("collapsed");
        } else {
          loadDiffSection(sec);
        }
        var tree = document.querySelector('.files a[href="#' + head.id + '"]');
        if (tree) { tree.classList.toggle("done", done); }
        a.textContent = done ? "unreview" : "reviewed";
        if (j.commit_done !== null && j.commit) {
          var c = document.querySelector('.side a[data-commit="' + j.commit + '"]');
          if (c) { c.classList.toggle("done", j.commit_done); }
        }
        updateProgress();
      });
  });

  updateProgress();

  // scrollIntoView would also move the page; the list alone scrolls, by the
  // minimum that brings the current entry fully into view
  var curEntry = document.querySelector(".commits a.commit.cur");
  if (curEntry) {
    var list = curEntry.parentElement;
    var lr = list.getBoundingClientRect();
    var cr = curEntry.getBoundingClientRect();
    if (cr.top < lr.top) { list.scrollTop += cr.top - lr.top; }
    else if (cr.bottom > lr.bottom) { list.scrollTop += cr.bottom - lr.bottom; }
  }

  var chips = document.querySelectorAll(".stat-chip[data-owner]");
  if (chips.length) {
    var fileEls = document.querySelectorAll("[data-owners]");
    var dirEls = document.querySelectorAll(".dir[data-prefix]");
    var activeOwner = null;
    function applyOwnerFilter() {
      chips.forEach(function (c) {
        c.classList.toggle("active", c.getAttribute("data-owner") === activeOwner);
      });
      fileEls.forEach(function (el) {
        var show = !activeOwner ||
          (" " + el.getAttribute("data-owners") + " ").indexOf(" " + activeOwner + " ") >= 0;
        el.style.display = show ? "" : "none";
      });
      dirEls.forEach(function (el) {
        var prefix = el.getAttribute("data-prefix");
        var show = !activeOwner;
        if (activeOwner) {
          fileEls.forEach(function (f) {
            if (f.style.display !== "none" &&
                f.getAttribute("data-path").indexOf(prefix) === 0) { show = true; }
          });
        }
        el.style.display = show ? "" : "none";
      });
    }
    chips.forEach(function (c) {
      c.addEventListener("click", function () {
        var owner = c.getAttribute("data-owner");
        activeOwner = activeOwner === owner ? null : owner;
        applyOwnerFilter();
      });
    });
  }
})();
</script>
</body>`

// pageData carries everything the page template injects. The fragment
// strings are escaped by the render functions that build them.
type pageData struct {
	Title      string
	Theme      string
	RevOpts    string
	Rev2Opts   string
	ThemeOpts  string
	SyntaxOpts string
	WidthMin   int
	WidthMax   int
	Width      int
	Context    int
	Sidebar    string
	Msgs       string
	FileCount  int
	FileTree   string
	Body       string
}

var pageTmpl = template.Must(template.New("page").Parse(pageSource))
