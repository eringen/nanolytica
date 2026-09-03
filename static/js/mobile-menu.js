(function () {
  const nav = document.querySelector('.public-nav');
  if (!nav) return;
  const button = nav.querySelector('.burger-btn');
  const menu = nav.querySelector('.mobile-menu');
  const explore = nav.querySelector('.public-explore');
  function closeMenu(restoreFocus) {
    menu.classList.add('hidden');
    button.setAttribute('aria-expanded', 'false');
    button.setAttribute('aria-label', 'Open menu');
    if (restoreFocus) button.focus();
  }
  document.addEventListener('click', function (event) {
    if (button.contains(event.target)) {
      const open = menu.classList.contains('hidden');
      menu.classList.toggle('hidden', !open);
      button.setAttribute('aria-expanded', String(open));
      button.setAttribute('aria-label', open ? 'Close menu' : 'Open menu');
      return;
    }
    if (!nav.contains(event.target) || event.target.closest('a')) closeMenu(false);
    if (!explore.contains(event.target) || event.target.closest('a')) explore.open = false;
  });
  document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    if (!menu.classList.contains('hidden')) closeMenu(true);
    if (explore.open) { explore.open = false; explore.querySelector('summary').focus(); }
  });
  matchMedia('(min-width: 72rem)').addEventListener('change', function () { closeMenu(false); explore.open = false; });
  function updatePage() {
    nav.querySelectorAll('a').forEach(function (link) {
      if (link.getAttribute('href') === location.pathname && location.pathname !== '/') link.setAttribute('aria-current', 'page');
      else link.removeAttribute('aria-current');
    });
    const titles = { '/': 'Privacy-first analytics', '/documents': 'Documentation', '/login': 'Sign in', '/register': 'Create an account' };
    if (titles[location.pathname]) document.title = titles[location.pathname] + ' — Nanolytica Cloud';
  }
  updatePage();
  document.addEventListener('talkdom:done', function (event) {
    if (event.target.id !== 'page-content') return;
    setTimeout(updatePage, 0);
    window.scrollTo({ top: 0, behavior: 'instant' });
  });
  addEventListener('popstate', updatePage);
})();
