// Applies the theme the user picked before the first paint. A file, not an inline script: the
// panel's CSP only runs scripts from its own origin (docs/adr/0009).
(function () {
  try {
    var t = localStorage.getItem("brp-theme");
    if (t === "dark" || t === "light") {
      document.documentElement.classList.add(t);
      document.documentElement.setAttribute("data-theme", t);
    }
  } catch (e) {}
})();
