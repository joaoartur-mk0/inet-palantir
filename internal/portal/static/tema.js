// Tema do portal: claro ou anoitecer. Carregado no <head>, antes do corpo,
// para a página não piscar no tema errado. A escolha fica no navegador; sem
// escolha, segue o sistema. Quem desenha com cores próprias (o mapa) ouve o
// evento "palantir:tema".
(function () {
  var KEY = 'palantir-tema';
  var root = document.documentElement;
  function saved() {
    try { return localStorage.getItem(KEY); } catch (e) { return null; }
  }
  function system() {
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  function apply(t) {
    root.setAttribute('data-theme', t);
    document.dispatchEvent(new CustomEvent('palantir:tema', {detail: t}));
  }
  apply(saved() || system());
  if (window.matchMedia) {
    var mq = window.matchMedia('(prefers-color-scheme: dark)');
    var follow = function () { if (!saved()) { apply(system()); } };
    if (mq.addEventListener) { mq.addEventListener('change', follow); }
  }
  window.palantirTema = function () { return root.getAttribute('data-theme'); };
  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('[data-alterna-tema]').forEach(function (b) {
      b.addEventListener('click', function () {
        var t = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
        try { localStorage.setItem(KEY, t); } catch (e) { /* sem armazenamento: vale só nesta página */ }
        apply(t);
      });
    });
  });
})();
