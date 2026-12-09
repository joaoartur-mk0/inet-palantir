// Caminho de uma VLAN (página /vlans/N): origens, passos e devices não
// alcançados, com as cores do tema atual.
(function () {
  'use strict';
  var box = document.getElementById('cy-vlan');
  if (!box || typeof cytoscape !== 'function') { return; }
  var vid = parseInt(box.getAttribute('data-vlan'), 10);
  if (!vid) { return; }
  function css(n) { return getComputedStyle(document.documentElement).getPropertyValue(n).trim(); }
  function styles() {
    return [
      {selector: 'node', style: {'label': 'data(label)', 'font-family': 'Poppins, system-ui, sans-serif', 'font-size': 10,
        'font-weight': 600, 'color': css('--text'), 'background-color': css('--vp-caminho'), 'text-valign': 'bottom', 'text-margin-y': 4}},
      {selector: 'node.origem', style: {'background-color': css('--vp-origem'), 'width': 34, 'height': 34, 'border-width': 3, 'border-color': css('--inet-lime')}},
      {selector: 'node.nao-verificado', style: {'background-color': css('--st-sem-cabo')}},
      {selector: 'node.nao-alcancado', style: {'background-color': css('--st-porta-down')}},
      {selector: 'edge', style: {'width': 2.5, 'curve-style': 'bezier', 'target-arrow-shape': 'triangle',
        'line-color': css('--st-ok'), 'target-arrow-color': css('--st-ok')}},
      {selector: 'edge.nao-verificado', style: {'line-color': css('--st-sem-cabo'), 'target-arrow-color': css('--st-sem-cabo'), 'line-style': 'dashed'}}
    ];
  }
  fetch('/api/v1/vlans/global/' + vid + '/path', {credentials: 'same-origin'}).then(function (r) {
    if (!r.ok) { throw new Error('HTTP ' + r.status); }
    return r.json();
  }).then(function (p) {
    var els = [], seen = {}, roots = [];
    function node(id, cls) {
      if (seen[id]) { if (cls === 'origem') { seen[id].classes = 'origem'; } return; }
      seen[id] = {data: {id: id, label: id}, classes: cls};
      els.push(seen[id]);
    }
    (p.origins || []).forEach(function (o) { node(o.device, 'origem'); if (roots.indexOf(o.device) < 0) { roots.push(o.device); } });
    (p.hops || []).forEach(function (h, i) {
      node(h.from, 'caminho');
      node(h.device, h.unverified ? 'nao-verificado' : 'caminho');
      els.push({data: {id: 'h' + i, source: h.from, target: h.device, a: h.out_if, b: h.in_if, tagged: h.tagged}, classes: h.unverified ? 'nao-verificado' : ''});
    });
    (p.unreached || []).forEach(function (d) { node(d, 'nao-alcancado'); });
    var cy = cytoscape({
      container: box, elements: els, style: styles(),
      layout: {name: 'breadthfirst', directed: true, roots: roots, spacingFactor: 1.2, animate: false}
    });
    cy.on('tap', 'node', function (ev) { window.location = '/equipamento?nome=' + encodeURIComponent(ev.target.id()); });
    document.addEventListener('palantir:tema', function () { cy.style().fromJson(styles()).update(); });
  }).catch(function (err) {
    var p = document.createElement('p');
    p.className = 'erro';
    p.style.padding = '1rem';
    p.textContent = 'Não foi possível carregar o caminho: ' + err.message;
    box.appendChild(p);
  });
})();
