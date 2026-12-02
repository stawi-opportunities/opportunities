// Site chrome without a framework: the phone menu (focus trap, Escape,
// scrim, closes past the desktop breakpoint). Loaded with `defer`.
(function () {
  var toggle = document.querySelector('[data-menu-toggle]');
  var panel = document.getElementById('mobile-nav');
  var scrim = document.querySelector('[data-menu-scrim]');
  if (!toggle || !panel) return;
  var openIcon = toggle.querySelector('[data-icon-open]');
  var closeIcon = toggle.querySelector('[data-icon-close]');
  var desktop = window.matchMedia('(min-width: 1024px)');

  function focusables() {
    return Array.prototype.filter.call(
      panel.querySelectorAll('a[href], button:not([disabled])'),
      function (el) { return el.offsetParent !== null; }
    );
  }
  function setOpen(open, restoreFocus) {
    toggle.setAttribute('aria-expanded', String(open));
    toggle.setAttribute('aria-label', open ? 'Close menu' : 'Menu');
    panel.hidden = !open;
    if (scrim) scrim.hidden = !open;
    if (openIcon) openIcon.hidden = open;
    if (closeIcon) closeIcon.hidden = !open;
    if (open) {
      var f = focusables();
      if (f[0]) f[0].focus();
      document.addEventListener('keydown', onKey);
    } else {
      document.removeEventListener('keydown', onKey);
      if (restoreFocus) toggle.focus();
    }
  }
  function onKey(e) {
    if (e.key === 'Escape') { e.preventDefault(); setOpen(false, true); return; }
    if (e.key !== 'Tab') return;
    var f = [toggle].concat(focusables());
    var first = f[0], last = f[f.length - 1];
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  }
  toggle.addEventListener('click', function () {
    setOpen(toggle.getAttribute('aria-expanded') !== 'true', false);
  });
  if (scrim) scrim.addEventListener('click', function () { setOpen(false, true); });
  desktop.addEventListener('change', function (e) { if (e.matches) setOpen(false, false); });
})();

// Footer light/dark switch. Same storage key as ThemeProvider and head.html.
(function () {
  var btn = document.querySelector('[data-theme-toggle]');
  if (!btn) return;
  var label = btn.querySelector('[data-theme-label]');
  var root = document.documentElement;
  function sync() { if (label) label.textContent = root.classList.contains('dark') ? 'Light mode' : 'Dark mode'; }
  btn.addEventListener('click', function () {
    var dark = !root.classList.contains('dark');
    root.classList.toggle('dark', dark);
    try { localStorage.setItem('stawi-theme', dark ? 'dark' : 'light'); } catch (e) {}
    window.dispatchEvent(new Event('stawi-theme-change'));
    sync();
  });
  sync();
})();
