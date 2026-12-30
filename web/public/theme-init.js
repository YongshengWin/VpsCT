// Applies the saved or system colour scheme before first paint. It is a file
// rather than an inline script because the Content-Security-Policy the
// controller sends allows scripts from its own origin only.
(function () {
  var t = localStorage.getItem("ctlvps-theme");
  var dark = t === "dark" || (t !== "light" && window.matchMedia("(prefers-color-scheme: dark)").matches);
  if (dark) document.documentElement.classList.add("dark");
})();
