// AIClean 官网语言切换：zh ⇄ en，写 localStorage + URL 参数记忆
(function () {
  var btn = document.getElementById('langBtn');
  function cur() { return document.documentElement.lang === 'en' ? 'en' : 'zh'; }
  function set(l) {
    document.documentElement.lang = l === 'en' ? 'en' : 'zh-CN';
    btn.textContent = l === 'en' ? '中' : 'EN';
    try { localStorage.setItem('aiclean-site-lang', l); } catch (e) {}
  }
  btn.textContent = cur() === 'en' ? '中' : 'EN';
  btn.addEventListener('click', function () { set(cur() === 'en' ? 'zh' : 'en'); });
})();
