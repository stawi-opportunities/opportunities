/* Stawi Hire job embed. Served as a classic script and executed on the
   employer's origin. Job text is written with textContent only: the JSON
   is untrusted input as far as the host page is concerned. */
(function () {
  var CSS = "__STAWI_EMBED_CSS__";
  var EMPTY = "No open roles right now";
  var UNAVAILABLE = "Open roles are unavailable right now.";
  var INVALID = "This careers embed link is not valid.";
  var COMPANY = /^[A-Za-z0-9][A-Za-z0-9_-]{0,79}$/;

  var script = document.currentScript;
  if (!script) {
    var found = document.querySelectorAll("script[src*='/embed/jobs.js']");
    script = found.length ? found[found.length - 1] : null;
  }
  if (!script || !script.parentNode) return;

  var target = script.getAttribute("data-container") || script.getAttribute("data-target") || "stawi-jobs";
  var root = document.getElementById(target);
  if (!root) {
    root = document.createElement("div");
    root.id = target;
    script.parentNode.insertBefore(root, script);
  }
  root.setAttribute("data-stawi-embed", "");
  root.setAttribute("role", "region");
  root.setAttribute("aria-label", "Open roles");
  root.setAttribute("aria-live", "polite");
  root.style.setProperty("--stawi-accent", accentOf(script.getAttribute("data-accent")));
  installCSS();

  var company = String(script.getAttribute("data-company") || "").trim();
  if (!COMPANY.test(company)) {
    show(INVALID);
    return;
  }
  var base = apiBase(script);
  if (!base) {
    show(UNAVAILABLE);
    return;
  }
  root.setAttribute("aria-busy", "true");
  show("Loading open roles…");
  fetch(base + "/api/companies/" + encodeURIComponent(company) + "/jobs", {
    credentials: "omit",
    headers: { Accept: "application/json" },
  })
    .then(function (res) {
      if (res.status === 400) {
        show(INVALID);
        return null;
      }
      if (!res.ok) throw new Error("status");
      return res.json();
    })
    .then(function (data) {
      if (data) render(data);
    })
    .catch(function () {
      show(UNAVAILABLE);
    });

  function installCSS() {
    if (document.getElementById("stawi-embed-style")) return;
    var style = document.createElement("style");
    style.id = "stawi-embed-style";
    style.textContent = CSS;
    (document.head || document.documentElement).appendChild(style);
  }

  function accentOf(raw) {
    var v = String(raw || "").trim();
    if (/^#[0-9a-fA-F]{3}$/.test(v) || /^#[0-9a-fA-F]{6}$/.test(v)) return v;
    return "#0f8534";
  }

  function apiBase(el) {
    var src = el.src || "";
    var cut = src.indexOf("/embed/jobs.js");
    if (cut < 0) return "";
    return src.slice(0, cut);
  }

  function show(text) {
    root.removeAttribute("aria-busy");
    root.replaceChildren();
    var p = document.createElement("p");
    p.className = "stawi-note";
    p.textContent = text;
    root.appendChild(p);
  }

  function safeURL(raw) {
    var text = String(raw || "").trim();
    if (!/^https?:\/\//i.test(text)) return "";
    var u;
    try {
      u = new URL(text);
    } catch (e) {
      return "";
    }
    if (u.protocol !== "https:" && u.protocol !== "http:") return "";
    if (u.username || u.password) return "";
    return u.href;
  }

  function metaLine(job) {
    var parts = [];
    if (job.location) parts.push(String(job.location));
    if (job.remote) parts.push("Remote");
    if (job.type) parts.push(String(job.type));
    if (job.posted_at) {
      var d = new Date(job.posted_at);
      if (!isNaN(d.getTime())) {
        parts.push(d.toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" }));
      }
    }
    return parts.join(" · ");
  }

  function render(data) {
    var jobs = data && Array.isArray(data.jobs) ? data.jobs : [];
    root.removeAttribute("aria-busy");
    root.replaceChildren();
    var ul = document.createElement("ul");
    for (var i = 0; i < jobs.length; i++) {
      var job = jobs[i] || {};
      var href = safeURL(job.url);
      var title = String(job.title || "").trim();
      if (!href || !title) continue;
      var li = document.createElement("li");
      var a = document.createElement("a");
      a.href = href;
      a.rel = "noopener noreferrer";
      var name = document.createElement("span");
      name.className = "stawi-title";
      name.textContent = title;
      a.appendChild(name);
      var meta = metaLine(job);
      if (meta) {
        var m = document.createElement("span");
        m.className = "stawi-meta";
        m.textContent = meta;
        a.appendChild(m);
      }
      li.appendChild(a);
      ul.appendChild(li);
    }
    if (!ul.childNodes.length) {
      show(EMPTY);
      return;
    }
    root.appendChild(ul);
  }
})();
