// Tela de topologia L2 do portal. Lê /api/v1/map e desenha com Cytoscape:
// devices agrupados pela role do NetBox, enlaces coloridos pelo estado,
// filtros por role e por estado, busca, painel de inspeção (com o detalhe
// do device de /api/v1/map/device) e destaque de VLAN. Nomes vindos dos equipamentos entram só por textContent, nunca como
// HTML.
(function () {
  'use strict';
  var box = document.getElementById('cy');
  if (!box || typeof cytoscape !== 'function') { return; }
  var site = box.getAttribute('data-site') || '';
  var vlan = parseInt(box.getAttribute('data-vlan'), 10) || 0;
  var GROUP = 'grupo␟';
  var STATES = [
    ['ok', 'ok'], ['sem-enlace', 'cabo sem enlace observado'], ['porta-down', 'porta down'],
    ['sem-cabo', 'enlace sem cabo'], ['duvida', 'visto por um lado só'], ['retirado', 'retirado (decommissioning)']
  ];
  var STATE_TEXT = {};
  STATES.forEach(function (s) { STATE_TEXT[s[0]] = s[1]; });
  var KEY_GROUP = 'palantir-mapa-agrupar';
  var inspetor = document.getElementById('inspetor');
  var filter = {role: null, state: null, q: ''};
  var NODE_H = 44;
  var cy, roles = [], roleColor = {}, mapData = null;
  // Detalhe dos devices já buscados (a foto não muda enquanto a página
  // está aberta) e o device que o painel mostra agora.
  var details = {}, shown = null;

  // ---------- utilidades ----------
  function css(name) { return getComputedStyle(document.documentElement).getPropertyValue(name).trim(); }
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) { e.className = cls; }
    if (text !== undefined && text !== null) { e.textContent = String(text); }
    return e;
  }
  function clear(e) { while (e.firstChild) { e.removeChild(e.firstChild); } }
  function roleName(r) { return r || 'sem role'; }
  function colorOf(r) { return css('--papel-' + ((roleColor[r] || 0) % 6 + 1)); }
  function savedGroup() {
    try { return localStorage.getItem(KEY_GROUP) !== '0'; } catch (e) { return true; }
  }

  // ---------- VLAN (mesmas regras do vlanpath.carry, ver M6.3) ----------
  function has(l) { return (l || []).indexOf(vlan) >= 0; }
  function vstate(e) {
    if (e.all_vlans || has(e.vlans)) { return 'na-vlan'; }
    if (e.all_vlans_one_side || has(e.vlans_one_side)) { return 'na-vlan-parcial'; }
    return e.vlans_complete ? 'fora-vlan' : 'sem-dado-vlan';
  }
  function carries(e) { return vstate(e).indexOf('na-vlan') === 0; }
  function vtext(e) {
    var t = e.all_vlans ? 'todas' : (e.vlans || []).join(',');
    if (e.all_vlans_one_side) { t += (t ? ' + ' : '') + 'todas por uma ponta'; }
    else if ((e.vlans_one_side || []).length) { t += (t ? ' + ' : '') + 'só uma ponta: ' + e.vlans_one_side.join(','); }
    return t;
  }

  // ---------- estilo (cores do tema atual) ----------
  function styles() {
    var font = 'Poppins, system-ui, sans-serif';
    var s = [
      {selector: 'node', style: {
        'shape': 'round-rectangle', 'width': 'data(w)', 'height': NODE_H, 'label': 'data(label)',
        'font-family': font, 'font-size': 11, 'font-weight': 600, 'color': css('--text'),
        'text-wrap': 'wrap', 'line-height': 1.3,
        'text-valign': 'center', 'text-halign': 'center', 'background-color': css('--no-bg'),
        'border-width': 2, 'border-color': 'data(color)', 'corner-radius': 9}},
      {selector: 'node:parent', style: {
        'shape': 'round-rectangle', 'background-color': css('--grupo-bg'), 'background-opacity': 0.8,
        'border-width': 1.5, 'border-color': 'data(color)', 'border-opacity': 0.7, 'padding': 18,
        'label': 'data(label)', 'text-valign': 'top', 'text-halign': 'center', 'text-margin-y': -6,
        'font-size': 12, 'font-weight': 700, 'color': 'data(color)', 'corner-radius': 14}},
      {selector: 'node.foreign', style: {'opacity': 0.45, 'border-style': 'dashed'}},
      {selector: 'node:selected', style: {'border-color': css('--sel'), 'border-width': 3.5}},
      {selector: 'edge', style: {'width': 2.5, 'curve-style': 'bezier', 'line-color': css('--st-sem-enlace')}},
      {selector: 'edge.ok', style: {'line-color': css('--st-ok')}},
      {selector: 'edge.sem-enlace', style: {'line-color': css('--st-sem-enlace'), 'line-style': 'dashed'}},
      {selector: 'edge.porta-down', style: {'line-color': css('--st-porta-down'), 'width': 3.5}},
      {selector: 'edge.sem-cabo', style: {'line-color': css('--st-sem-cabo'), 'line-style': 'dashed'}},
      {selector: 'edge.duvida', style: {'line-color': css('--st-duvida'), 'line-style': 'dotted'}},
      {selector: 'edge.retirado', style: {'line-color': css('--st-retirado'), 'line-style': 'dotted', 'width': 1.5, 'opacity': 0.7}},
      {selector: 'edge.sem-fio', style: {'line-style': 'dashed', 'line-dash-pattern': [10, 4], 'width': 3.5}},
      {selector: '.fora-vlan', style: {'opacity': 0.2}},
      {selector: 'edge.sem-dado-vlan', style: {'line-color': css('--st-sem-dado'), 'opacity': 0.5}},
      {selector: 'edge.na-vlan', style: {'line-color': css('--st-vlan'), 'width': 5, 'line-style': 'solid'}},
      {selector: 'edge.na-vlan-parcial', style: {'line-color': css('--st-vlan'), 'width': 4, 'line-style': 'dashed'}},
      // Agrupado, os devices ficam em grade: o enlace faz um arco para não
      // passar por cima de devices que não fazem parte dele.
      {selector: 'edge.arco', style: {'curve-style': 'unbundled-bezier', 'control-point-distances': [46], 'control-point-weights': [0.5]}},
      {selector: 'edge:selected', style: {'width': 6, 'z-index': 10}},
      {selector: '.apagado', style: {'opacity': 0.12}}
    ];
    return s;
  }

  // ---------- montagem ----------
  function groupNodes() {
    var counts = {};
    mapData.nodes.forEach(function (n) { if (!n.foreign) { counts[n.role || ''] = (counts[n.role || ''] || 0) + 1; } });
    return Object.keys(counts).map(function (r) {
      return {group: 'nodes', selectable: false, data: {id: GROUP + r, label: roleName(r) + ' · ' + counts[r], role: r, isGroup: true, color: colorOf(r)}};
    });
  }

  function elements(grouped) {
    var els = [], inVLAN = {};
    if (grouped) { els = groupNodes(); }
    mapData.edges.forEach(function (e) { if (vlan && carries(e)) { inVLAN[e.source] = inVLAN[e.target] = true; } });
    mapData.nodes.forEach(function (n) {
      // Caixa com o nome e, embaixo, o IP de gerência.
      var ip = n.ip || '';
      var d = {id: n.id, label: ip ? n.id + '\n' + ip : n.id, ip: ip, role: n.role || '', site: n.site || '',
        platform: n.platform || '', foreign: !!n.foreign, color: colorOf(n.role || ''),
        w: Math.max(96, Math.max(n.id.length, ip.length) * 7 + 28)};
      if (grouped && !n.foreign) { d.parent = GROUP + (n.role || ''); }
      els.push({group: 'nodes', data: d, classes: (n.foreign ? 'foreign' : '') + (vlan && !inVLAN[n.id] ? ' fora-vlan' : '')});
    });
    mapData.edges.forEach(function (e) {
      var cls = e.state + (e.wireless ? ' sem-fio' : '');
      if (vlan) { cls += ' ' + vstate(e); }
      els.push({group: 'edges', data: {id: e.id, source: e.source, target: e.target, a: e.a_if, b: e.b_if,
        state: e.state, wireless: !!e.wireless, origin: e.origin || '', cable: e.cable_id || 0, vlans: vtext(e),
        vstate: vlan ? vstate(e) : ''}, classes: cls});
    });
    return els;
  }

  // Agrupado: cada role vira um bloco com os devices em grade, e os blocos
  // ficam em fileiras (como as classes do diagrama de referência); os de
  // outros POPs ficam numa fileira própria embaixo. O cose embaralha blocos
  // compostos e os sobrepõe.
  function gridPositions() {
    var GAP_X = 14, GAP_Y = 22, CELL_H = NODE_H, PAD = 22, HEAD = 26, BLOCK_GAP = 56, ROW_MAX = 1500;
    var pos = {}, blocks = [];
    var byRole = {};
    var foreign = [];
    cy.nodes('[!isGroup]').forEach(function (n) {
      if (n.data('foreign')) { foreign.push(n); return; }
      (byRole[n.data('role')] = byRole[n.data('role')] || []).push(n);
    });
    function block(list) {
      list.sort(function (a, b) { return a.id().localeCompare(b.id()); });
      var cols = Math.min(4, Math.ceil(Math.sqrt(list.length)));
      var cw = 0;
      list.forEach(function (n) { cw = Math.max(cw, n.data('w')); });
      var rows = Math.ceil(list.length / cols);
      return {list: list, cols: cols, cw: cw, w: cols * cw + (cols - 1) * GAP_X + 2 * PAD,
        h: HEAD + rows * CELL_H + (rows - 1) * GAP_Y + 2 * PAD};
    }
    roles.forEach(function (r) { if (byRole[r]) { blocks.push(block(byRole[r])); } });
    var x = 0, y = 0, rowH = 0;
    function place(b) {
      if (x > 0 && x + b.w > ROW_MAX) { x = 0; y += rowH + BLOCK_GAP; rowH = 0; }
      b.list.forEach(function (n, i) {
        var c = i % b.cols, r = Math.floor(i / b.cols);
        pos[n.id()] = {x: x + PAD + c * (b.cw + GAP_X) + b.cw / 2, y: y + HEAD + PAD + r * (CELL_H + GAP_Y) + CELL_H / 2};
      });
      x += b.w + BLOCK_GAP;
      rowH = Math.max(rowH, b.h);
    }
    blocks.forEach(place);
    if (foreign.length) {
      x = 0; y += rowH + BLOCK_GAP * 1.5; rowH = 0;
      var fb = block(foreign);
      fb.cols = Math.min(8, foreign.length);
      place(fb);
    }
    return pos;
  }

  function layout() {
    var grouped = cy.nodes('[?isGroup]').length > 0;
    cy.edges().toggleClass('arco', grouped);
    if (grouped) {
      var pos = gridPositions();
      cy.layout({name: 'preset', animate: false, fit: true, padding: 40,
        positions: function (n) { return pos[n.id()]; }}).run();
      return;
    }
    cy.layout({name: 'cose', animate: false, padding: 40, nodeDimensionsIncludeLabels: true,
      idealEdgeLength: function () { return 110; }, nodeRepulsion: function () { return 9000; },
      componentSpacing: 90, nestingFactor: 1.1}).run();
  }

  function setGrouped(on) {
    cy.batch(function () {
      if (on) {
        cy.add(groupNodes());
        cy.nodes().forEach(function (n) {
          if (!n.data('isGroup') && !n.data('foreign')) { n.move({parent: GROUP + n.data('role')}); }
        });
      } else {
        cy.nodes().forEach(function (n) { if (!n.data('isGroup') && n.isChild()) { n.move({parent: null}); } });
        cy.nodes('[?isGroup]').remove();
      }
    });
    layout();
    applyFilter();
  }

  // ---------- filtros e busca ----------
  function nodeFilterOn() { return filter.role !== null || filter.q !== ''; }
  function nodeMatch(n) {
    if (filter.role !== null && n.data('role') !== filter.role) { return false; }
    if (filter.q) {
      var hay = [n.id(), n.data('ip'), n.data('role'), n.data('platform'), n.data('site')].join(' ').toLowerCase();
      if (hay.indexOf(filter.q) < 0) { return false; }
    }
    return true;
  }
  function applyFilter() {
    cy.batch(function () {
      var devices = cy.nodes('[!isGroup]');
      var matched = {}, touched = {};
      devices.forEach(function (n) { matched[n.id()] = nodeMatch(n); });
      cy.edges().forEach(function (e) {
        var stateOK = filter.state === null || e.data('state') === filter.state;
        var nodeOK = !nodeFilterOn() || matched[e.source().id()] || matched[e.target().id()];
        var on = stateOK && nodeOK;
        e.toggleClass('apagado', !on);
        if (on && filter.state !== null) { touched[e.source().id()] = touched[e.target().id()] = true; }
      });
      devices.forEach(function (n) {
        var on = matched[n.id()] && (filter.state === null || nodeFilterOn() || touched[n.id()]);
        n.toggleClass('apagado', !on);
      });
      cy.nodes('[?isGroup]').forEach(function (g) {
        g.toggleClass('apagado', g.children().filter(function (c) { return !c.hasClass('apagado'); }).length === 0);
      });
    });
    syncPills();
  }

  function pill(label, count, swatch, line) {
    var b = el('button', 'pilula');
    b.type = 'button';
    if (swatch) {
      var i = el('i', line ? 'traco' : '');
      i.style.background = swatch;
      b.appendChild(i);
    }
    b.appendChild(document.createTextNode(label + ' '));
    if (count !== null) { b.appendChild(el('small', '', count)); }
    return b;
  }

  function buildPills() {
    var rbox = document.getElementById('filtro-role'), sbox = document.getElementById('filtro-estado');
    clear(rbox); clear(sbox);
    var rc = {}, sc = {};
    // Conta só os devices do POP, como o rótulo da caixa da role; os de
    // outros POPs entram no total.
    mapData.nodes.forEach(function (n) { if (!n.foreign) { rc[n.role || ''] = (rc[n.role || ''] || 0) + 1; } });
    mapData.edges.forEach(function (e) { sc[e.state] = (sc[e.state] || 0) + 1; });
    var all = pill('Todas as roles', mapData.nodes.length, null);
    all.dataset.role = '\u0000';
    rbox.appendChild(all);
    roles.forEach(function (r) {
      var b = pill(roleName(r), rc[r] || 0, colorOf(r));
      b.dataset.role = r;
      rbox.appendChild(b);
    });
    var allS = pill('Todos os enlaces', mapData.edges.length, null);
    allS.dataset.state = '\u0000';
    sbox.appendChild(allS);
    STATES.forEach(function (s) {
      if (!sc[s[0]]) { return; }
      var b = pill(s[1], sc[s[0]], css('--st-' + s[0]), true);
      b.dataset.state = s[0];
      sbox.appendChild(b);
    });
    rbox.onclick = function (ev) {
      var b = ev.target.closest('.pilula');
      if (!b) { return; }
      filter.role = b.dataset.role === '\u0000' ? null : b.dataset.role;
      applyFilter();
    };
    sbox.onclick = function (ev) {
      var b = ev.target.closest('.pilula');
      if (!b) { return; }
      filter.state = b.dataset.state === '\u0000' ? null : b.dataset.state;
      applyFilter();
    };
    syncPills();
  }

  function syncPills() {
    document.querySelectorAll('#filtro-role .pilula').forEach(function (b) {
      var r = b.dataset.role === '\u0000' ? null : b.dataset.role;
      b.setAttribute('aria-pressed', String(r === filter.role));
      var i = b.querySelector('i');
      if (i && r !== null) { i.style.background = colorOf(r); }
    });
    document.querySelectorAll('#filtro-estado .pilula').forEach(function (b) {
      var s = b.dataset.state === '\u0000' ? null : b.dataset.state;
      b.setAttribute('aria-pressed', String(s === filter.state));
      var i = b.querySelector('i');
      if (i && s !== null) { i.style.background = css('--st-' + s); }
    });
  }

  // ---------- painel de inspeção ----------
  function dl(rows) {
    var d = el('dl');
    rows.forEach(function (r) {
      if (r[1] === '' || r[1] === null || r[1] === undefined) { return; }
      d.appendChild(el('dt', '', r[0]));
      var dd = el('dd', r[2] || '', r[1]);
      d.appendChild(dd);
    });
    return d;
  }

  function stateSelo(st) {
    var cls = st === 'ok' ? 'selo ok' : (st === 'porta-down' ? 'selo erro' : (st === 'retirado' || st === 'sem-enlace' ? 'selo' : 'selo aviso'));
    return el('span', cls, STATE_TEXT[st] || st);
  }

  function showSummary() {
    clear(inspetor);
    shown = null;
    inspetor.appendChild(el('h3', '', 'Resumo'));
    inspetor.appendChild(dl([
      ['POP', site === '*' ? 'todos os POPs' : site],
      ['Devices', mapData.nodes.length],
      ['Enlaces', mapData.edges.length],
      ['Roles', roles.length],
      ['VLAN', vlan ? String(vlan) : '']
    ]));
    var sc = {};
    mapData.edges.forEach(function (e) { sc[e.state] = (sc[e.state] || 0) + 1; });
    inspetor.appendChild(el('h4', '', 'Legenda dos enlaces'));
    var ul = el('ul', 'legenda-lista');
    STATES.forEach(function (s) {
      var li = el('li'), i = el('i');
      i.style.borderTopColor = css('--st-' + s[0]);
      if (s[0] !== 'ok' && s[0] !== 'porta-down') { i.style.borderTopStyle = (s[0] === 'duvida' || s[0] === 'retirado') ? 'dotted' : 'dashed'; }
      li.appendChild(i);
      li.appendChild(el('span', '', s[1] + (sc[s[0]] ? ' · ' + sc[s[0]] : '')));
      ul.appendChild(li);
    });
    var li = el('li'), i = el('i');
    i.style.borderTopColor = css('--muted'); i.style.borderTopStyle = 'dashed'; i.style.borderTopWidth = '4px';
    li.appendChild(i); li.appendChild(el('span', '', 'sem fio (wireless link)'));
    ul.appendChild(li);
    inspetor.appendChild(ul);
    inspetor.appendChild(el('p', 'muted', 'Nós tracejados e esmaecidos são de outros POPs. Clique num device ou enlace para ver os detalhes.'));
  }

  var DASH = '—';
  function orDash(v) { return v === '' || v === null || v === undefined ? DASH : v; }
  // dlAll mostra todas as linhas: o que falta aparece como "—".
  function dlAll(rows) {
    var d = el('dl');
    rows.forEach(function (r) {
      d.appendChild(el('dt', '', r[0]));
      var v = orDash(r[1]);
      d.appendChild(el('dd', v === DASH ? 'muted' : (r[2] || ''), v));
    });
    return d;
  }
  function speed(mbps) {
    if (!mbps) { return ''; }
    if (mbps >= 1000) { return (mbps / 1000) + 'G'; }
    return mbps + 'M';
  }
  function portStatus(p) {
    if (p.admin_up === false) { return el('span', 'selo', 'desativada'); }
    if (p.oper_up === true) { return el('span', 'selo ok', 'up'); }
    if (p.oper_up === false) { return el('span', 'selo erro', 'down'); }
    return el('span', 'selo', '?');
  }
  function portVLANs(p) {
    var parts = [];
    if (p.mode) { parts.push(p.mode); }
    if (p.native) { parts.push('nativa ' + p.native); }
    if ((p.tagged || []).length) { parts.push('tag ' + p.tagged.join(',')); }
    return parts.join(' · ');
  }

  function vlanChips(list) {
    var box = el('div', 'chips');
    list.forEach(function (v) {
      var a = el('a', 'chip', v.id);
      a.href = '/vlans/' + encodeURIComponent(v.id);
      if (v.name) { a.title = v.name; a.appendChild(el('small', '', v.name)); }
      box.appendChild(a);
    });
    return box;
  }

  function interfacesTable(list) {
    var wrap = el('div', 'interfaces');
    var input = null;
    if (list.length > 12) {
      input = el('input', 'filtro-if');
      input.type = 'search';
      input.placeholder = 'Filtrar interfaces…';
      input.setAttribute('aria-label', 'Filtrar interfaces');
      wrap.appendChild(input);
    }
    var t = el('table', 'tabela-if'), head = el('tr');
    ['Interface', 'Estado', 'Vel.', 'Modo / VLANs'].forEach(function (h) { head.appendChild(el('th', '', h)); });
    var thead = el('thead');
    thead.appendChild(head);
    t.appendChild(thead);
    var body = el('tbody');
    list.forEach(function (p) {
      var tr = el('tr');
      var name = el('td', 'porta', p.name);
      if (p.description) { name.appendChild(el('small', 'desc', p.description)); }
      tr.appendChild(name);
      var st = el('td');
      st.appendChild(portStatus(p));
      tr.appendChild(st);
      tr.appendChild(el('td', 'porta', speed(p.speed_mbps)));
      tr.appendChild(el('td', 'porta', portVLANs(p)));
      tr.dataset.busca = [p.name, p.description, p.mode, p.native, (p.tagged || []).join(' ')].join(' ').toLowerCase();
      body.appendChild(tr);
    });
    t.appendChild(body);
    wrap.appendChild(t);
    if (input) {
      input.addEventListener('input', function () {
        var q = input.value.trim().toLowerCase();
        body.querySelectorAll('tr').forEach(function (tr) { tr.hidden = q !== '' && tr.dataset.busca.indexOf(q) < 0; });
      });
    }
    return wrap;
  }

  // fillDetail completa o painel com o que a foto guarda do device.
  function fillDetail(n, slot, d) {
    clear(slot);
    slot.appendChild(dlAll([
      ['IP', d.ip || n.data('ip'), 'porta'],
      ['MAC', d.mac, 'porta'],
      ['Fabricante', d.vendor],
      ['Role', n.data('role')],
      ['Modelo', d.model],
      ['POP', n.data('site') + (n.data('foreign') ? ' (outro POP)' : '')],
      ['Platform', n.data('platform')],
      ['Enlaces', n.connectedEdges().length]
    ]));
    var vlans = d.vlans || [];
    slot.appendChild(el('h4', '', 'VLANs · ' + (d.all_vlans ? 'todas' : vlans.length)));
    if (d.all_vlans) {
      // Porta que aceita todas: a lista mostra só as que as portas citam.
      slot.appendChild(el('p', 'muted', 'Uma porta aceita todas as VLANs (tagged-all).'));
    }
    if (vlans.length) { slot.appendChild(vlanChips(vlans)); }
    else if (!d.all_vlans) { slot.appendChild(el('p', 'muted', 'nenhuma VLAN observada')); }
    var ifs = d.interfaces || [];
    slot.appendChild(el('h4', '', 'Interfaces · ' + ifs.length));
    slot.appendChild(ifs.length ? interfacesTable(ifs) : el('p', 'muted', 'nenhuma interface observada'));
  }

  // loadDetail busca o detalhe na mesma foto do mapa aberto (foto=): se a
  // foto mudou, o servidor responde 409 e o painel pede para recarregar.
  // Só o detalhe encontrado fica guardado.
  function loadDetail(name) {
    if (details[name]) { return Promise.resolve(details[name]); }
    var url = '/api/v1/map/device?nome=' + encodeURIComponent(name);
    if (mapData.takenAt) { url += '&foto=' + encodeURIComponent(mapData.takenAt); }
    return fetch(url, {credentials: 'same-origin'})
      .then(function (r) {
        if (r.status === 404) { return {}; }
        if (r.status === 409) {
          return r.json().then(function (b) { throw new Error(b.message || 'a topologia mudou: recarregue a página'); });
        }
        if (!r.ok) { throw new Error('HTTP ' + r.status); }
        return r.json().then(function (d) { details[name] = d; return d; });
      });
  }

  function showNode(n) {
    clear(inspetor);
    shown = n.id();
    var cab = el('div', 'cab'), ic = el('span', 'icone', roleName(n.data('role')).slice(0, 2).toUpperCase());
    ic.style.background = n.data('color');
    cab.appendChild(ic);
    var t = el('div');
    t.appendChild(el('h3', '', n.id()));
    t.appendChild(el('span', 'muted porta', n.data('ip') || roleName(n.data('role'))));
    cab.appendChild(t);
    inspetor.appendChild(cab);
    var slot = el('div', 'detalhe');
    // Enquanto o detalhe não chega, o que o mapa já sabe.
    slot.appendChild(dl([
      ['IP', n.data('ip'), 'porta'],
      ['Role', n.data('role')],
      ['POP', n.data('site') + (n.data('foreign') ? ' (outro POP)' : '')],
      ['Platform', n.data('platform')],
      ['Enlaces', n.connectedEdges().length]
    ]));
    slot.appendChild(el('p', 'muted', 'Carregando o detalhe…'));
    inspetor.appendChild(slot);
    var acoes = el('div', 'acoes'), a = el('a', 'botao', 'Abrir página do equipamento');
    a.href = '/equipamento?nome=' + encodeURIComponent(n.id());
    acoes.appendChild(a);
    inspetor.appendChild(acoes);
    var edges = n.connectedEdges();
    if (edges.length) {
      inspetor.appendChild(el('h4', '', 'Vizinhos'));
      var ul = el('ul');
      edges.forEach(function (e) {
        var mine = e.source().id() === n.id();
        var li = el('li');
        var dot = el('i');
        dot.style.cssText = 'display:inline-block;width:.6rem;height:.6rem;border-radius:99px;flex-shrink:0;background:' + css('--st-' + e.data('state'));
        li.appendChild(dot);
        li.appendChild(el('span', 'porta', (mine ? e.data('a') : e.data('b')) + ' → ' + (mine ? e.target().id() : e.source().id()) + ' ' + (mine ? e.data('b') : e.data('a'))));
        li.onclick = function () { cy.elements().unselect(); e.select(); showEdge(e); };
        ul.appendChild(li);
      });
      inspetor.appendChild(ul);
    }
    loadDetail(n.id())
      .then(function (d) { if (shown === n.id()) { fillDetail(n, slot, d); } })
      .catch(function (err) {
        if (shown !== n.id()) { return; }
        var p = slot.querySelector('p.muted');
        if (p) { p.className = 'erro'; p.textContent = 'Não foi possível carregar o detalhe: ' + err.message; }
      });
  }

  function showEdge(e) {
    clear(inspetor);
    shown = null;
    inspetor.appendChild(el('h3', '', e.data('wireless') ? 'Enlace sem fio' : 'Enlace'));
    inspetor.appendChild(stateSelo(e.data('state')));
    var cable = e.data('cable') ? (e.data('wireless') ? 'wireless link #' : 'cabo #') + e.data('cable') + ' no NetBox' : 'sem conexão no NetBox';
    var vs = {'na-vlan': 'passa pelo enlace', 'na-vlan-parcial': 'só uma ponta informa', 'fora-vlan': 'não passa', 'sem-dado-vlan': 'sem dado de VLAN'};
    inspetor.appendChild(dl([
      ['Ponta A', e.source().id()], ['Porta A', e.data('a'), 'porta'],
      ['Ponta B', e.target().id()], ['Porta B', e.data('b'), 'porta'],
      ['Origem', e.data('origin')], ['VLANs', e.data('vlans'), 'porta'],
      ['VLAN ' + vlan, vlan ? vs[e.data('vstate')] : ''], ['NetBox', cable]
    ]));
    var acoes = el('div', 'acoes');
    [e.source(), e.target()].forEach(function (n) {
      var b = el('button', 'sec', n.id());
      b.type = 'button';
      b.onclick = function () { cy.elements().unselect(); n.select(); showNode(n); };
      acoes.appendChild(b);
    });
    inspetor.appendChild(acoes);
  }

  // ---------- zoom ----------
  function zoomLabel() { document.getElementById('zoom-pct').textContent = Math.round(cy.zoom() * 100) + '%'; }
  function bindZoom() {
    document.querySelectorAll('[data-zoom]').forEach(function (b) {
      b.addEventListener('click', function () {
        var z = b.getAttribute('data-zoom');
        if (z === 'fit') { cy.fit(undefined, 40); return; }
        cy.zoom({level: cy.zoom() * parseFloat(z), renderedPosition: {x: cy.width() / 2, y: cy.height() / 2}});
      });
    });
    cy.on('zoom', zoomLabel);
    zoomLabel();
  }

  // ---------- início ----------
  function start(m) {
    mapData = {nodes: m.nodes || [], edges: m.edges || [], takenAt: m.taken_at || ''};
    var seen = {};
    mapData.nodes.forEach(function (n) { seen[n.role || ''] = true; });
    roles = Object.keys(seen).sort(function (a, b) { return (a === '') - (b === '') || a.localeCompare(b); });
    roles.forEach(function (r, i) { roleColor[r] = i; });
    var grouped = savedGroup();
    var chk = document.getElementById('agrupar');
    chk.checked = grouped;
    cy = cytoscape({container: box, elements: elements(grouped), style: styles(), wheelSensitivity: 0.3,
      minZoom: 0.1, maxZoom: 4});
    layout();
    buildPills();
    showSummary();
    bindZoom();
    chk.addEventListener('change', function () {
      try { localStorage.setItem(KEY_GROUP, chk.checked ? '1' : '0'); } catch (e) { /* vale só nesta página */ }
      setGrouped(chk.checked);
    });
    var busca = document.getElementById('busca');
    busca.addEventListener('input', function () { filter.q = busca.value.trim().toLowerCase(); applyFilter(); });
    busca.addEventListener('keydown', function (ev) {
      if (ev.key !== 'Enter') { return; }
      ev.preventDefault();
      var hit = cy.nodes('[!isGroup]').filter(function (n) { return !n.hasClass('apagado'); });
      if (!hit.length) { return; }
      cy.fit(hit, 80);
      if (hit.length === 1) { cy.elements().unselect(); hit.select(); showNode(hit[0]); }
    });
    cy.on('tap', 'node', function (ev) {
      var n = ev.target;
      if (n.data('isGroup')) {
        filter.role = filter.role === n.data('role') ? null : n.data('role');
        applyFilter();
        return;
      }
      showNode(n);
    });
    cy.on('tap', 'edge', function (ev) { showEdge(ev.target); });
    cy.on('tap', function (ev) { if (ev.target === cy) { showSummary(); } });
    document.addEventListener('palantir:tema', function () {
      cy.nodes().forEach(function (n) { n.data('color', colorOf(n.data('role'))); });
      cy.style().fromJson(styles()).update();
      syncPills();
      var sel = cy.$(':selected');
      if (sel.length === 1 && !sel.data('isGroup')) { if (sel.isNode()) { showNode(sel[0]); } else { showEdge(sel[0]); } } else { showSummary(); }
    });
  }

  fetch('/api/v1/map?site=' + encodeURIComponent(site), {credentials: 'same-origin'})
    .then(function (r) { if (!r.ok) { throw new Error('HTTP ' + r.status); } return r.json(); })
    .then(start)
    .catch(function (err) {
      clear(inspetor);
      inspetor.appendChild(el('p', 'erro', 'Não foi possível carregar o mapa: ' + err.message));
    });
})();
