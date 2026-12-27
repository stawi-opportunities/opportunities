// Recovers a page whose script files are gone. Every release replaces the
// hashed files in /app/assets/, so a page opened before one asks for names
// that now answer 404. Inlined in head.html, so it cannot go missing itself.
//
// failed()  a script did not load: reload once, else say so with a button.
// started() the page works: a later release may reload it again.
//
// It never loops: each build (named by its main script) is reloaded at most
// once per tab, and a reloaded page must start before another reload.
(function () {
  var KEY = "stawi.pageReload";
  var CHOICE =
    "button:not([role=tab],[role=menuitem]),[role=button],[role=checkbox],[role=radio],[role=switch],[role=option]";
  var touched = false; // the visitor typed or chose something
  var leaving = false;
  var handled = false;

  function touch(e) {
    if (e.type !== "click") {
      touched = true;
      return;
    }
    // Choices made with buttons (chips, "Remove", a tick). Tabs and the
    // site's header and footer hold nothing to lose.
    var b = e.target.closest && e.target.closest(CHOICE);
    if (b && !b.closest("header,nav,footer")) touched = true;
  }
  ["input", "change", "drop", "click"].forEach(function (t) {
    document.addEventListener(t, touch, true);
  });

  // Leaving the page cancels its downloads: that is not a missing file.
  function leave() {
    leaving = true;
  }
  window.addEventListener("beforeunload", leave);

  function build() {
    var s = document.querySelector("script[data-main]");
    return s ? s.getAttribute("src") : "";
  }

  /** Records the reload; false when this page must not reload itself. */
  function mayReload() {
    try {
      var m = JSON.parse(sessionStorage.getItem(KEY) || '{"builds":[]}');
      if (m.waiting || m.builds.indexOf(build()) >= 0) return false;
      m.builds.push(build());
      m.waiting = true;
      var v = JSON.stringify(m);
      sessionStorage.setItem(KEY, v);
      return sessionStorage.getItem(KEY) === v;
    } catch (e) {
      return false;
    }
  }

  function button(parent, className, label, onClick) {
    var b = document.createElement("button");
    b.type = "button";
    b.className = className;
    b.textContent = label;
    b.addEventListener("click", onClick);
    parent.appendChild(b);
  }

  function say() {
    if (!document.body) {
      document.addEventListener("DOMContentLoaded", say);
      return;
    }
    var box = document.createElement("div");
    box.id = "page-files-message";
    box.setAttribute("role", "alert");
    box.className =
      "fixed inset-x-4 bottom-4 z-[100] mx-auto flex max-w-lg flex-col items-start gap-3 rounded-2xl border border-muted bg-surface p-5 text-main shadow-pop";
    var p = document.createElement("p");
    p.textContent = touched
      ? "Part of this page did not load. Reloading clears anything you have not saved, so save or copy it first."
      : "This page did not load fully. Please reload it. If that does not help, try again in a few minutes.";
    box.appendChild(p);
    var row = document.createElement("div");
    row.className = "flex flex-wrap gap-3";
    button(row, "btn-primary", "Reload page", function () {
      api.reload();
    });
    // The box covers the form being saved.
    if (touched) {
      button(row, "btn-secondary", "Not now", function () {
        box.remove();
      });
    }
    box.appendChild(row);
    document.body.appendChild(box);
  }

  var api = (window.stawiPageFiles = {
    reload: function () {
      window.location.reload();
    },
    failed: function () {
      if (handled) return;
      if (leaving) {
        // Still here after a while (a download or mailto: link): a real failure.
        leaving = false;
        setTimeout(api.failed, 5000);
        return;
      }
      handled = true;
      if (!touched && mayReload()) api.reload();
      else say();
    },
    started: function () {
      // A page listening for beforeunload may lose the fast Back button.
      window.removeEventListener("beforeunload", leave);
      leaving = false;
      try {
        var m = JSON.parse(sessionStorage.getItem(KEY) || "null");
        if (!m || !m.waiting) return;
        m.waiting = false;
        sessionStorage.setItem(KEY, JSON.stringify(m));
      } catch (e) {}
    },
  });
})();
