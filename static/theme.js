// Applies the saved or system colour theme before the page is drawn,
// so there is no flash of the wrong theme. Loaded without defer.
(function () {
  var theme = null;
  try { theme = localStorage.getItem('forum-theme'); } catch (e) {}
  if (theme !== 'dark' && theme !== 'light') {
    theme = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  document.documentElement.setAttribute('data-theme', theme);
})();
