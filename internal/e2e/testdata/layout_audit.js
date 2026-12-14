// layout_audit reports what looks crooked on the page as it is now:
// content that spills out of its box without an ellipsis (or a scrollbar
// it is meant to have), siblings that overlap, and colours off the palette
// (each must be a palette token, or a mix of two, as color-mix makes them).
// It returns a JSON list of findings, empty when the page is clean.
(() => {
  const found = new Set();
  const say = (kind, el, extra) => found.add(kind + ': ' + who(el) + (extra ? ' ' + extra : ''));
  const who = (el) => {
    const tag = (e) => e.tagName.toLowerCase() + (e.classList.length ? '.' + [...e.classList].join('.') : '');
    const t = (el.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 32);
    return (el.parentElement ? tag(el.parentElement) + ' > ' : '') + tag(el) + (t ? ' "' + t + '"' : '');
  };
  const css = new Map();
  const style = (el) => { let s = css.get(el); if (!s) { s = getComputedStyle(el); css.set(el, s); } return s; };
  const shown = (el) => {
    if (el.closest('svg') || el.closest('.sk') || el.closest('.tip')) return false;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1 || r.bottom < 0 || r.right < 0 || r.top > innerHeight || r.left > innerWidth) return false;
    const s = style(el);
    return s.visibility !== 'hidden' && s.display !== 'none' && el.checkVisibility({ opacityProperty: true, visibilityProperty: true });
  };
  const all = [...document.body.querySelectorAll("*")].filter(shown);
  const allSet = new Set(all);

  // 1. Spills: a box whose content (its text, or a child in the flow:
  // not a badge placed on its corner) is wider or taller than it, with no
  // ellipsis and no scrolling of its own.
  const past = (el, side) => {
    const b = el.getBoundingClientRect(), s = style(el);
    const edge = side === 'x' ? b.right - parseFloat(s.borderRightWidth) + 1 : b.bottom - parseFloat(s.borderBottomWidth) + 2;
    for (const k of el.childNodes) {
      let r;
      if (k.nodeType === 3) {
        if (!k.textContent.trim()) continue;
        const rg = document.createRange();
        rg.selectNodeContents(k);
        r = rg.getBoundingClientRect();
      } else if (k.nodeType === 1 && allSet.has(k) && style(k).position !== 'absolute' && style(k).position !== 'fixed') {
        r = k.getBoundingClientRect();
      } else continue;
      if ((side === 'x' ? r.right : r.bottom) > edge) return true;
    }
    return false;
  };
  for (const el of all) {
    const s = style(el);
    if (s.display === 'inline' || el.clientWidth === 0) continue;
    const scrolls = (o) => o === 'auto' || o === 'scroll';
    if (el.scrollWidth > el.clientWidth + 1 && !scrolls(s.overflowX) && s.textOverflow !== 'ellipsis' && past(el, 'x')) say('spills sideways', el, el.scrollWidth + '>' + el.clientWidth);
    if (el.scrollHeight > el.clientHeight + 2 && !scrolls(s.overflowY) && el.clientHeight > 0 && past(el, 'y')) say('spills down', el, el.scrollHeight + '>' + el.clientHeight);
  }
  if (document.documentElement.scrollWidth > innerWidth + 1) found.add('the page scrolls sideways');

  // 2. Overlaps: two siblings in the flow whose boxes cross.
  const inFlow = (el) => { const p = style(el).position; return (p === 'static' || p === 'relative') && style(el).display !== 'contents'; };
  for (const el of all) {
    const kids = [...el.children].filter((k) => allSet.has(k) && inFlow(k)).map((k) => [k, k.getBoundingClientRect()]).sort((a, b) => a[1].top - b[1].top);
    for (let i = 0; i < kids.length; i++) {
      for (let j = i + 1; j < kids.length && kids[j][1].top < kids[i][1].bottom; j++) {
        const a = kids[i][1], b = kids[j][1];
        const w = Math.min(a.right, b.right) - Math.max(a.left, b.left), h = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
        if (w > 1.5 && h > 1.5) say('overlaps', kids[i][0], 'and ' + who(kids[j][0]));
      }
    }
  }

  // 3. Colours: the palette is every colour token, as the browser
  // resolves it.
  const parse = (v) => {
    let m = /^rgba?\(([\d.]+),\s*([\d.]+),\s*([\d.]+)(?:,\s*([\d.]+))?\)$/.exec(v);
    if (m) return [+m[1], +m[2], +m[3], m[4] === undefined ? 1 : +m[4]];
    m = /^color\(srgb ([\d.e-]+) ([\d.e-]+) ([\d.e-]+)(?: \/ ([\d.]+))?\)$/.exec(v);
    if (m) return [m[1] * 255, m[2] * 255, m[3] * 255, m[4] === undefined ? 1 : +m[4]];
    return null;
  };
  const box = document.createElement('div');
  box.style.cssText = 'position:absolute;visibility:hidden;color:rgb(1, 2, 3)';
  const probe = document.createElement('span');
  box.append(probe);
  document.body.append(box);
  const pal = [];
  const names = new Set();
  for (const sheet of document.styleSheets) {
    let rules;
    try { rules = sheet.cssRules; } catch { continue; }
    const walk = (rs) => { for (const r of rs) { if (r.cssRules) walk(r.cssRules); if (r.style) for (const p of r.style) if (p.startsWith('--')) names.add(p); } };
    walk(rules);
  }
  for (const n of names) {
    probe.style.color = 'var(' + n + ')';
    const v = getComputedStyle(probe).color;
    if (v === 'rgb(1, 2, 3)') continue;
    const c = parse(v);
    if (c) pal.push(c);
  }
  box.remove();
  const near = (c, p) => Math.abs(c[0] - p[0]) <= 3 && Math.abs(c[1] - p[1]) <= 3 && Math.abs(c[2] - p[2]) <= 3;
  const onSegment = (c, p, q) => {
    const d = [q[0] - p[0], q[1] - p[1], q[2] - p[2]];
    const dd = d[0] * d[0] + d[1] * d[1] + d[2] * d[2];
    if (dd === 0) return near(c, p);
    const t = Math.max(0, Math.min(1, ((c[0] - p[0]) * d[0] + (c[1] - p[1]) * d[1] + (c[2] - p[2]) * d[2]) / dd));
    return near(c, [p[0] + t * d[0], p[1] + t * d[1], p[2] + t * d[2]]);
  };
  const ok = new Map();
  const inPalette = (v) => {
    if (ok.has(v)) return ok.get(v);
    const c = parse(v);
    let good = !c || c[3] === 0 || pal.some((p) => near(c, p));
    for (let i = 0; !good && i < pal.length; i++) for (let j = i + 1; !good && j < pal.length; j++) good = onSegment(c, pal[i], pal[j]);
    ok.set(v, good);
    return good;
  };
  for (const el of all) {
    const s = style(el);
    const props = ['color', 'background-color'];
    for (const side of ['top', 'right', 'bottom', 'left']) if (parseFloat(s.getPropertyValue('border-' + side + '-width')) > 0) props.push('border-' + side + '-color');
    for (const p of props) {
      const v = s.getPropertyValue(p);
      if (!inPalette(v)) say('off-palette ' + p, el, v);
    }
  }
  return JSON.stringify([...found].sort());
})()
