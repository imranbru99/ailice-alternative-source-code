(() => {
  // The page of something that is being worked on is refreshed when it moves on. Fields that somebody fills in stay as they are.
  const box = document.getElementById('live');
  if (box) {
    const kind = box.dataset.trial ? 'trial' : 'inquiry', id = box.dataset[kind];
    let timer, busy = false, again = false;
    const load = async () => {
      if (busy) { again = true; return; }
      if (box.contains(document.activeElement) && /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName) || [...box.querySelectorAll('input:not([type=hidden]),textarea')].some(i => i.value !== i.defaultValue)) { timer = setTimeout(load, 3000); return; }
      busy = true;
      const page = await fetch(location.href, { headers: { accept: 'text/html' } }).then(r => r.ok ? r.text() : '', () => '');
      const next = page && new DOMParser().parseFromString(page, 'text/html').getElementById('live');
      if (next) {
        const open = [...box.querySelectorAll('details')].map(d => d.open);
        [...next.querySelectorAll('details')].forEach((d, i) => { if (open[i]) d.open = true; });
        box.replaceChildren(...next.childNodes);
      }
      busy = false; if (again) { again = false; soon(); }
    };
    const soon = () => { clearTimeout(timer); timer = setTimeout(load, 500); };
    window.live?.addEventListener(kind, e => { if (String(JSON.parse(e.data).id) === id) soon(); });
    if (box.querySelector('.q-running')) soon();
  }
  // Marked words of a source go into the form, with their place in the text.
  const form = document.querySelector('.pick'), paper = document.querySelector('.paper');
  if (form && paper) document.addEventListener('selectionchange', () => {
    const s = getSelection(), text = s.toString().trim();
    if (!text || !s.rangeCount || !paper.contains(s.anchorNode) || !paper.contains(s.focusNode)) return;
    form.elements.quote.value = text;
    const r = s.getRangeAt(0), p = (r.startContainer.nodeType === 3 ? r.startContainer.parentElement : r.startContainer).closest('[data-from]');
    if (!p) { form.elements.at.value = ''; return; }
    const before = document.createRange(); before.setStart(p, 0); before.setEnd(r.startContainer, r.startOffset);
    const lead = s.toString().length - s.toString().trimStart().length;
    form.elements.at.value = +p.dataset.from + new TextEncoder().encode(before.toString() + s.toString().slice(0, lead)).length;
  });
  const here = document.getElementById('here'); if (here && location.hash === '#here') here.scrollIntoView({ block: 'center' });
})();
