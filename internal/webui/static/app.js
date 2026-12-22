(() => {
  const state = {
    tab: 'notes',
    notes: [],
    atoms: [],
    current: null,
    dirty: false,
    mode: 'split',
    saveTimer: null,
  };

  const $ = (id) => document.getElementById(id);

  async function api(path, opts = {}) {
    const res = await fetch(path, opts);
    if (!res.ok) {
      let msg = res.statusText;
      try { const j = await res.json(); msg = j.error || msg; } catch {}
      throw new Error(msg);
    }
    return res.json();
  }

  function toast(msg) {
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    clearTimeout(el._t);
    el._t = setTimeout(() => el.classList.add('hidden'), 2800);
  }

  function esc(s = '') {
    return String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  }

  function renderMarkdown(md) {
    if (!md) return '<p class="empty-note">(catatan kosong)</p>';
    let src = md.replace(/^---\n[\s\S]*?\n---\n?/, '');
    const blocks = [];
    src = src.replace(/```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g, (_, lang, code) => {
      const idx = blocks.length;
      blocks.push(`<pre><code>${esc(code)}</code></pre>`);
      return `\u0000BLOCK${idx}\u0000`;
    });
    const lines = src.split('\n');
    const html = [];
    let inList = false;
    const closeList = () => { if (inList) { html.push('</ul>'); inList = false; } };

    for (const line of lines) {
      if (line.startsWith('\u0000BLOCK')) {
        closeList();
        const idx = parseInt(line.replace(/\D/g, ''), 10);
        html.push(blocks[idx] || '');
        continue;
      }
      let m;
      if ((m = line.match(/^(#{1,6})\s+(.+)$/))) {
        closeList();
        const lvl = m[1].length;
        html.push(`<h${lvl}>${inlineMD(m[2])}</h${lvl}>`);
      } else if ((m = line.match(/^\s*[-*]\s+\[([ xX])\]\s+(.*)$/))) {
        closeList();
        const checked = m[1].toLowerCase() === 'x' ? 'checked' : '';
        html.push(`<div class="task-line"><input type="checkbox" ${checked} disabled /><span>${inlineMD(m[2])}</span></div>`);
      } else if ((m = line.match(/^\s*[-*]\s+(.+)$/))) {
        if (!inList) { html.push('<ul>'); inList = true; }
        html.push(`<li>${inlineMD(m[1])}</li>`);
      } else if ((m = line.match(/^>\s?(.*)$/))) {
        closeList();
        html.push(`<blockquote>${inlineMD(m[1])}</blockquote>`);
      } else if (line.trim() === '') {
        closeList();
      } else {
        closeList();
        html.push(`<p>${inlineMD(line)}</p>`);
      }
    }
    closeList();
    return html.join('\n');
  }

  function inlineMD(s) {
    let out = esc(s);
    out = out.replace(/!\[([^\]]*)\]\(([^)]+)\)/g, '<img alt="$1" src="$2" />');
    out = out.replace(/\[([^\]]+)\]\(([^)]+)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>');
    out = out.replace(/\[\[([^\]|]+)(?:\|([^\]]+))?\]\]/g, (_, target, alias) => {
      const label = alias || target;
      return `<a class="wikilink" data-ref="${esc(target)}">${label}</a>`;
    });
    out = out.replace(/`([^`]+)`/g, '<code>$1</code>');
    out = out.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    out = out.replace(/\*([^*]+)\*/g, '<em>$1</em>');
    out = out.replace(/(^|\s)#([A-Za-z][A-Za-z0-9_/-]*)/g, '$1<span class="tag-pill" data-tag="$2">#$2</span>');
    return out;
  }

  function updatePreview() {
    $('notePreview').innerHTML = renderMarkdown($('noteBody').value);
    $('notePreview').querySelectorAll('a.wikilink').forEach((a) => {
      a.addEventListener('click', () => openOrCreateRef(a.dataset.ref));
    });
    $('notePreview').querySelectorAll('.tag-pill').forEach((t) => {
      t.addEventListener('click', () => { switchTab('tags'); renderSidebar(t.dataset.tag); });
    });
  }

  async function refreshAll() {
    const [statusResp, notes, atoms] = await Promise.all([
      api('/api/status'),
      api('/api/items?only=notes&order=updated'),
      api('/api/items?only=atoms&order=importance'),
    ]);
    $('versionBadge').textContent = statusResp.version || 'v2';
    state.notes = notes || [];
    state.atoms = atoms || [];
    renderSidebar();
  }

  async function openNote(ref) {
    try {
      const data = await api('/api/item?ref=' + encodeURIComponent(ref));
      state.current = data.item;
      state.dirty = false;
      $('notePath').value = data.item.path || '';
      $('noteTitle').value = data.item.title || '';
      $('noteBody').value = data.item.body || '';
      $('saveState').textContent = 'Tersimpan';
      updatePreview();
      renderInspector(data);
      $('sidebar').classList.remove('open');
      renderSidebar();
    } catch (e) {
      toast(e.message);
    }
  }

  async function openOrCreateRef(ref) {
    try {
      await openNote(ref);
    } catch {
      const p = ref.endsWith('.md') ? ref : ref + '.md';
      state.current = null;
      $('notePath').value = p;
      $('noteTitle').value = ref.replace(/\.md$/, '');
      $('noteBody').value = `# ${ref.replace(/\.md$/, '')}\n\n`;
      state.dirty = true;
      updatePreview();
      await saveCurrent();
    }
  }

  function renderInspector(data) {
    const ol = $('outlineList');
    if (data.outline && data.outline.length) {
      ol.classList.remove('empty-note');
      ol.innerHTML = data.outline.map((h) => `<div class="meta-link" style="padding-left:${(h.level - 1) * 10 + 6}px">${esc(h.text)}</div>`).join('');
    } else {
      ol.classList.add('empty-note');
      ol.textContent = 'Belum ada heading';
    }
    const bl = $('backlinksList');
    if (data.backlinks && data.backlinks.length) {
      bl.classList.remove('empty-note');
      bl.innerHTML = data.backlinks.map((l) => `<div class="meta-link" data-ref="${esc(l.src_id)}">← ${esc(l.src_title || l.src_id)}</div>`).join('');
      bl.querySelectorAll('.meta-link').forEach((el) => el.addEventListener('click', () => openNote(el.dataset.ref)));
    } else {
      bl.classList.add('empty-note');
      bl.textContent = 'Belum ada tautan masuk';
    }
  }

  async function saveCurrent() {
    const title = $('noteTitle').value.trim() || 'Untitled';
    const path = $('notePath').value.trim() || (title.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') + '.md');
    const body = $('noteBody').value;
    $('saveState').textContent = 'Menyimpan…';
    try {
      const data = await api('/api/note', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: state.current ? state.current.id : '', path, title, body, kind: state.current ? state.current.kind : 'note' }),
      });
      state.current = data.item;
      state.dirty = false;
      $('notePath').value = data.item.path;
      $('saveState').textContent = 'Tersimpan';
      renderInspector(data);
      await refreshAll();
    } catch (e) {
      $('saveState').textContent = 'Gagal!';
      toast('Gagal simpan: ' + e.message);
    }
  }

  function scheduleSave() {
    state.dirty = true;
    $('saveState').textContent = 'Belum disimpan…';
    updatePreview();
    clearTimeout(state.saveTimer);
    state.saveTimer = setTimeout(saveCurrent, 900);
  }

  function switchTab(tab) {
    state.tab = tab;
    document.querySelectorAll('.tab').forEach((b) => b.classList.toggle('active', b.dataset.tab === tab));
    renderSidebar();
  }

  async function renderSidebar(filterTag = '') {
    const body = $('sidebarBody');
    if (state.tab === 'notes') {
      const groups = {};
      for (const n of state.notes) {
        const parts = (n.path || '').split('/');
        const folder = parts.length > 1 ? parts.slice(0, -1).join('/') : 'Root';
        (groups[folder] = groups[folder] || []).push(n);
      }
      const folders = Object.keys(groups).sort();
      if (!folders.length) {
        body.innerHTML = '<p class="empty-note">Belum ada catatan. Klik <b>+ Catatan</b> atau <b>Hari Ini</b>.</p>';
        return;
      }
      body.innerHTML = folders.map((f) =>
        `<div class="tree-folder">${esc(f)}</div>` +
        groups[f].map((n) => `<div class="list-item ${state.current && state.current.id === n.id ? 'active' : ''}" data-ref="${esc(n.id)}"><div class="t">${esc(n.title)}</div><div class="s">${esc(n.path)}</div></div>`).join('')
      ).join('');
      body.querySelectorAll('.list-item').forEach((el) => el.addEventListener('click', () => openNote(el.dataset.ref)));
    } else if (state.tab === 'search') {
      body.innerHTML = `<input id="sideSearch" class="search-box" placeholder="Cari catatan & memori…" /><div id="sideSearchRes"></div>`;
      const run = async () => {
        const q = $('sideSearch').value.trim();
        if (!q) { $('sideSearchRes').innerHTML = ''; return; }
        const res = await api('/api/search?q=' + encodeURIComponent(q));
        const hits = res.Hits || [];
        $('sideSearchRes').innerHTML = hits.length
          ? hits.map((h) => `<div class="list-item" data-ref="${esc(h.Item.id)}" data-kind="${esc(h.Item.kind)}"><div class="t">${esc(h.Item.title)}</div><div class="s">${esc(h.Item.kind)} · ${esc(h.Snippet || '')}</div></div>`).join('')
          : `<p class="empty-note">${esc((res.Notes || ['Tidak ada hasil']).join(' '))}</p>`;
        $('sideSearchRes').querySelectorAll('.list-item').forEach((el) => el.addEventListener('click', () => {
          if (['note', 'daily', 'doc', 'journal'].includes(el.dataset.kind)) openNote(el.dataset.ref);
          else toast('Memori AI: lihat di tab Memori');
        }));
      };
      $('sideSearch').addEventListener('input', () => { clearTimeout(body._st); body._st = setTimeout(run, 200); });
      $('sideSearch').focus();
    } else if (state.tab === 'memory') {
      const ho = await api('/api/handoff');
      let html = `<button class="primary-btn" style="width:100%;margin-bottom:10px" id="btnAddAtom">+ Tambah Memori AI</button>`;
      if (ho) {
        html += `<div class="stat-card"><strong>HANDOFF @${esc(ho.device_id)}</strong><br/>Goal: ${esc(ho.goal)}<br/>Next: ${esc(ho.next_step)}</div>`;
      }
      html += state.atoms.map((a) => `<div class="list-item" data-id="${esc(a.id)}"><div class="t">${a.pinned ? '<span class="pin">★</span>' : ''}${esc(a.title)}</div><div class="s">[${esc(a.kind)}] ${esc(a.entity || a.scope)} — ${esc(a.body || '')}</div></div>`).join('') || '<p class="empty-note">Belum ada memori atomik.</p>';
      body.innerHTML = html;
      $('btnAddAtom').addEventListener('click', () => $('atomModal').classList.remove('hidden'));
    } else if (state.tab === 'tasks') {
      const tasks = await api('/api/tasks?open=0');
      if (!tasks || !tasks.length) {
        body.innerHTML = '<p class="empty-note">Tidak ada checklist (- [ ]).</p>';
        return;
      }
      body.innerHTML = tasks.map((t) => `<label class="list-item" style="display:flex;gap:8px;align-items:flex-start"><input type="checkbox" data-item="${esc(t.item_id)}" data-line="${t.line}" ${t.done ? 'checked' : ''} /><div><div class="t" style="${t.done ? 'text-decoration:line-through;opacity:.6' : ''}">${esc(t.text)}</div><div class="s">${esc(t.item_title)}</div></div></label>`).join('');
      body.querySelectorAll('input[type=checkbox]').forEach((cb) => cb.addEventListener('change', async () => {
        await api('/api/tasks/toggle', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ item_id: cb.dataset.item, line: parseInt(cb.dataset.line, 10) }) });
        toast('Tugas diperbarui');
        if (state.current && state.current.id === cb.dataset.item) openNote(cb.dataset.item);
        renderSidebar();
      }));
    } else if (state.tab === 'tags') {
      const tags = await api('/api/tags');
      if (filterTag) {
        const items = await api('/api/items?tag=' + encodeURIComponent(filterTag));
        body.innerHTML = `<button class="ghost-btn" id="btnAllTags" style="margin-bottom:8px">← Semua tag</button><div class="tree-folder">#${esc(filterTag)}</div>` +
          items.map((it) => `<div class="list-item" data-ref="${esc(it.id)}" data-kind="${esc(it.kind)}"><div class="t">${esc(it.title)}</div><div class="s">${esc(it.kind)}</div></div>`).join('');
        $('btnAllTags').addEventListener('click', () => renderSidebar());
        body.querySelectorAll('.list-item').forEach((el) => el.addEventListener('click', () => openNote(el.dataset.ref)));
        return;
      }
      body.innerHTML = (tags || []).map((t) => `<div class="list-item" data-tag="${esc(t.tag)}"><div class="t">#${esc(t.tag)}</div><div class="s">${t.count} item</div></div>`).join('') || '<p class="empty-note">Belum ada tag.</p>';
      body.querySelectorAll('.list-item').forEach((el) => el.addEventListener('click', () => renderSidebar(el.dataset.tag)));
    } else if (state.tab === 'sync') {
      const [stResp, conflicts] = await Promise.all([api('/api/status'), api('/api/conflicts')]);
      const st = stResp.status;
      let html = `<div class="stat-card">
        <strong>Vault</strong>: ${esc((st.meta.vault_id || '').slice(0, 13))}…<br/>
        <strong>Device</strong>: ${esc(st.meta.device_id)}<br/>
        <strong>Catatan</strong>: ${st.notes} · <strong>Memori</strong>: ${st.atoms}<br/>
        <strong>Event Log</strong>: ${st.events} · <strong>Vektor</strong>: ${st.vectors}<br/>
        <strong>Lampiran</strong>: ${st.blobs}<br/>
        <strong>Embedding</strong>: ${esc(st.embedder || 'lexical (FTS5+fuzzy)')}
      </div>
      <a class="primary-btn" style="display:block;text-align:center;text-decoration:none;margin-bottom:10px" href="/api/backup">⬇ Download Backup (.otakbak)</a>`;
      if (conflicts && conflicts.length) {
        html += `<div class="tree-folder">Konflik (${conflicts.length})</div>` + conflicts.map((c) => `
          <div class="conflict-card">
            <strong>${esc(c.title)}</strong> (${esc(c.remote_device)})<br/>
            <span class="empty-note">${esc(c.note)}</span>
            <div style="display:flex;gap:6px;margin-top:8px">
              <button class="ghost-btn" data-cid="${esc(c.id)}" data-choice="local">Pakai Lokal</button>
              <button class="ghost-btn" data-cid="${esc(c.id)}" data-choice="remote">Pakai Remote</button>
            </div>
          </div>`).join('');
      } else {
        html += '<p class="empty-note">✓ Tidak ada konflik sync.</p>';
      }
      body.innerHTML = html;
      body.querySelectorAll('button[data-cid]').forEach((btn) => btn.addEventListener('click', async () => {
        await api('/api/conflicts/resolve', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: btn.dataset.cid, choice: btn.dataset.choice }) });
        toast('Konflik diselesaikan');
        renderSidebar();
      }));
    }
  }

  // Graph view (simple canvas force layout).
  async function drawGraph() {
    const incAtoms = $('graphAtoms').checked ? '1' : '0';
    const data = await api('/api/graph?atoms=' + incAtoms);
    const canvas = $('graphCanvas');
    const ctx = canvas.getContext('2d');
    const W = canvas.width, H = canvas.height;
    const nodes = (data.nodes || []).map((n, i) => ({
      ...n,
      x: W / 2 + Math.cos(i * 2.3) * Math.min(W, H) * 0.32,
      y: H / 2 + Math.sin(i * 2.3) * Math.min(W, H) * 0.32,
      vx: 0, vy: 0,
    }));
    const idx = Object.fromEntries(nodes.map((n, i) => [n.id, i]));
    const edges = (data.edges || []).filter((e) => idx[e.source] !== undefined && idx[e.target] !== undefined);
    for (let step = 0; step < 90; step++) {
      for (let i = 0; i < nodes.length; i++) {
        for (let j = i + 1; j < nodes.length; j++) {
          const dx = nodes[j].x - nodes[i].x, dy = nodes[j].y - nodes[i].y;
          const d2 = dx * dx + dy * dy + 25;
          const f = 1400 / d2;
          nodes[i].vx -= dx * f * 0.03; nodes[i].vy -= dy * f * 0.03;
          nodes[j].vx += dx * f * 0.03; nodes[j].vy += dy * f * 0.03;
        }
      }
      for (const e of edges) {
        const a = nodes[idx[e.source]], b = nodes[idx[e.target]];
        const dx = b.x - a.x, dy = b.y - a.y;
        a.vx += dx * 0.02; a.vy += dy * 0.02;
        b.vx -= dx * 0.02; b.vy -= dy * 0.02;
      }
      for (const n of nodes) {
        n.vx += (W / 2 - n.x) * 0.008; n.vy += (H / 2 - n.y) * 0.008;
        n.vx *= 0.82; n.vy *= 0.82;
        n.x = Math.max(40, Math.min(W - 40, n.x + n.vx));
        n.y = Math.max(30, Math.min(H - 30, n.y + n.vy));
      }
    }
    ctx.clearRect(0, 0, W, H);
    ctx.strokeStyle = 'rgba(139,148,167,0.35)';
    for (const e of edges) {
      const a = nodes[idx[e.source]], b = nodes[idx[e.target]];
      ctx.beginPath(); ctx.moveTo(a.x, a.y); ctx.lineTo(b.x, b.y); ctx.stroke();
    }
    ctx.font = '12px sans-serif';
    for (const n of nodes) {
      ctx.fillStyle = n.is_atom ? '#34d399' : '#7c5cff';
      ctx.beginPath(); ctx.arc(n.x, n.y, 5 + Math.min(8, n.links), 0, Math.PI * 2); ctx.fill();
      ctx.fillStyle = getComputedStyle(document.documentElement).getPropertyValue('--text').trim() || '#fff';
      ctx.fillText((n.title || '').slice(0, 26), n.x + 10, n.y + 4);
    }
    canvas.onclick = (ev) => {
      const rect = canvas.getBoundingClientRect();
      const x = (ev.clientX - rect.left) * (W / rect.width);
      const y = (ev.clientY - rect.top) * (H / rect.height);
      const hit = nodes.find((n) => Math.hypot(n.x - x, n.y - y) < 18);
      if (hit && !hit.is_atom) { $('graphModal').classList.add('hidden'); openNote(hit.id); }
    };
  }

  // Event bindings.
  document.querySelectorAll('.tab').forEach((b) => b.addEventListener('click', () => switchTab(b.dataset.tab)));
  document.querySelectorAll('.seg').forEach((b) => b.addEventListener('click', () => {
    document.querySelectorAll('.seg').forEach((x) => x.classList.remove('active'));
    b.classList.add('active');
    $('workspace').className = 'workspace mode-' + b.dataset.mode;
  }));
  $('btnMenu').addEventListener('click', () => $('sidebar').classList.toggle('open'));
  $('btnTheme').addEventListener('click', () => {
    const html = document.documentElement;
    html.dataset.theme = html.dataset.theme === 'dark' ? 'light' : 'dark';
  });
  $('btnNewNote').addEventListener('click', () => {
    state.current = null;
    $('notePath').value = '';
    $('noteTitle').value = '';
    $('noteBody').value = '';
    $('noteTitle').focus();
    updatePreview();
  });
  $('btnDaily').addEventListener('click', async () => {
    const data = await api('/api/daily', { method: 'POST' });
    state.current = data.item;
    $('notePath').value = data.item.path;
    $('noteTitle').value = data.item.title;
    $('noteBody').value = data.item.body;
    updatePreview();
    renderInspector(data);
    await refreshAll();
  });
  $('btnSave').addEventListener('click', saveCurrent);
  $('btnDelete').addEventListener('click', async () => {
    if (!state.current || !confirm(`Hapus "${state.current.title}"?`)) return;
    await api('/api/item/' + state.current.id, { method: 'DELETE' });
    state.current = null;
    $('notePath').value = ''; $('noteTitle').value = ''; $('noteBody').value = '';
    updatePreview();
    await refreshAll();
    toast('Catatan dihapus');
  });
  $('noteBody').addEventListener('input', scheduleSave);
  $('noteTitle').addEventListener('input', scheduleSave);
  $('fileUpload').addEventListener('change', async (e) => {
    const f = e.target.files[0];
    if (!f) return;
    const fd = new FormData();
    fd.append('file', f);
    if (state.current) fd.append('item_id', state.current.id);
    const up = await api('/api/blobs', { method: 'POST', body: fd });
    const ta = $('noteBody');
    const snip = f.type.startsWith('image/') ? `\n![${up.name}](${up.url})\n` : `\n[${up.name}](${up.url})\n`;
    ta.value += snip;
    scheduleSave();
    toast('Lampiran diunggah');
  });

  $('distillForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      const res = await api('/api/atom', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          kind: $('distillKind').value,
          title: $('distillTitle').value,
          body: $('distillBody').value,
          entity: $('distillEntity').value,
          pinned: $('distillPin').checked,
          source_ref: state.current ? state.current.id : '',
        }),
      });
      toast(res.DupBlocked ? res.Notes[0] : 'Memori AI tersimpan');
      e.target.reset();
      await refreshAll();
    } catch (err) { toast(err.message); }
  });

  $('atomForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      const tags = $('atomTags').value.split(',').map((s) => s.trim()).filter(Boolean);
      const res = await api('/api/atom', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          kind: $('atomKind').value, title: $('atomTitle').value, body: $('atomBody').value,
          entity: $('atomEntity').value, tags, pinned: $('atomPin').checked,
        }),
      });
      toast(res.DupBlocked ? res.Notes[0] : 'Memori AI disimpan');
      $('atomModal').classList.add('hidden');
      e.target.reset();
      await refreshAll();
    } catch (err) { toast(err.message); }
  });
  $('btnCloseAtom').addEventListener('click', () => $('atomModal').classList.add('hidden'));

  $('btnGraph').addEventListener('click', () => { $('graphModal').classList.remove('hidden'); drawGraph(); });
  $('graphAtoms').addEventListener('change', drawGraph);
  $('btnCloseGraph').addEventListener('click', () => $('graphModal').classList.add('hidden'));

  const openQuick = () => { $('quickModal').classList.remove('hidden'); $('quickInput').value = ''; $('quickInput').focus(); renderQuick(''); };
  $('btnQuick').addEventListener('click', openQuick);
  const renderQuick = (q) => {
    const ql = q.toLowerCase();
    const list = state.notes.filter((n) => !ql || n.title.toLowerCase().includes(ql) || (n.path || '').toLowerCase().includes(ql)).slice(0, 12);
    $('quickResults').innerHTML = list.map((n) => `<div class="list-item" data-ref="${esc(n.id)}"><div class="t">${esc(n.title)}</div><div class="s">${esc(n.path)}</div></div>`).join('') || '<p class="empty-note">Tekan Enter untuk buat catatan baru.</p>';
    $('quickResults').querySelectorAll('.list-item').forEach((el) => el.addEventListener('click', () => { $('quickModal').classList.add('hidden'); openNote(el.dataset.ref); }));
  };
  $('quickInput').addEventListener('input', (e) => renderQuick(e.target.value));
  $('quickInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && $('quickInput').value.trim()) {
      $('quickModal').classList.add('hidden');
      openOrCreateRef($('quickInput').value.trim());
    }
  });

  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') { e.preventDefault(); saveCurrent(); }
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); openQuick(); }
    if (e.key === 'Escape') {
      $('quickModal').classList.add('hidden');
      $('graphModal').classList.add('hidden');
      $('atomModal').classList.add('hidden');
    }
  });

  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js').catch(() => {});
  }

  refreshAll().then(() => {
    if (state.notes.length) openNote(state.notes[0].id);
  });
})();
