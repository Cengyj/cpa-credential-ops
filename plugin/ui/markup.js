export const escapeHTML = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  );

export const previewLimit = 1024 * 1024;

export function exceedsPreviewLimit(source) {
  // A UTF-16 code unit needs at most three UTF-8 bytes.
  return source.length > previewLimit ||
    (source.length * 3 > previewLimit && new TextEncoder().encode(source).byteLength > previewLimit);
}

function previewCandidate(raw, explicit = false) {
  const source = raw.trim().replace(/^(?:<!--[\s\S]*?-->\s*)+/, '');
  // Select the outermost scene before looking at any SVG inside its layout.
  const root = /(?:^|\n)[\t ]*(?:<!doctype\s+html(?=[\s>])|<(html|svg|style|body|head|main|div|section|article|header|footer|aside|figure|picture|span|p|table|h[1-6])(?=[\s/>]))/i.exec(source);
  if (!root) return null;
  const tag = (root[1] || 'html').toLowerCase();
  const start = root.index + root[0].indexOf('<');
  let rest = source.slice(start);
  if (tag !== 'svg' && tag !== 'html') {
    const hasArtwork = /<svg(?=[\s/>])/i.test(rest) ||
      (/<style(?=[\s>])/i.test(rest) && /<\/style\s*>/i.test(rest));
    if (!explicit && !hasArtwork && !(start === 0 && new RegExp(`</${tag}\\s*>$`, 'i').test(rest))) return null;
    if (start > 0) {
      const last = rest.lastIndexOf('<');
      const close = /^<\/[\w:-]+\s*>/.exec(rest.slice(last));
      if (close) rest = rest.slice(0, last + close[0].length);
    }
    return { kind: 'html', source: rest };
  }
  if (tag === 'svg' && !explicit && !/\b(?:viewBox|width|height|xmlns)\s*=|<(?:g|path|circle|rect|ellipse|line|polyline|polygon|text|defs|symbol|use)\b/i.test(rest)) return null;
  let end = 0;
  for (const match of rest.matchAll(new RegExp(`</${tag}\\s*>`, 'gi'))) end = match.index + match[0].length;
  if (tag === 'svg' && end) {
    // HTML fragments may put their animation stylesheet immediately after the drawing.
    const styles = /\s*<style(?=[\s>])[^>]*>[\s\S]*?<\/style\s*>/iy;
    const svgEnd = end;
    styles.lastIndex = end;
    while (styles.exec(rest)) end = styles.lastIndex;
    if (end > svgEnd) return { kind: 'html', source: rest.slice(0, end) };
  }
  return { kind: tag, source: end ? rest.slice(0, end) : rest };
}

// Extract only standalone markup; surrounding explanations remain in the saved source.
export function previewSource(raw) {
  if (typeof raw !== 'string' || !raw.trim()) return null;
  const fences = /(?:^|\n)[\t ]{0,3}(`{3,}|~{3,})([\w-]*)[\t ]*\r?\n/g;
  const outside = [];
  let cursor = 0, match;
  while ((match = fences.exec(raw))) {
    outside.push(raw.slice(cursor, match.index));
    const rest = raw.slice(fences.lastIndex);
    const closing = new RegExp(`(?:^|\\n)[\\t ]{0,3}${match[1][0]}{${match[1].length},}[\\t ]*(?=\\r?\\n|$)`).exec(rest);
    const content = closing ? rest.slice(0, closing.index) : rest;
    const language = match[2].toLowerCase();
    if (['', 'html', 'svg', 'xml'].includes(language)) {
      const candidate = previewCandidate(content.replace(/^\s*<\?xml\b[\s\S]*?\?>\s*/i, ''), language !== '');
      if (candidate) return candidate;
    }
    cursor = closing ? fences.lastIndex + closing.index + closing[0].length : raw.length;
    fences.lastIndex = cursor;
  }
  outside.push(raw.slice(cursor));
  return previewCandidate(outside.join('\n').replace(/^\s*<\?xml\b[\s\S]*?\?>\s*/i, ''));
}

const svgNamespace = 'http://www.w3.org/2000/svg';
const svgShapes = new Set(['g', 'path', 'circle', 'ellipse', 'rect', 'line', 'polyline', 'polygon', 'text', 'tspan', 'use']);
const visualAttributes = new Set([
  'x', 'y', 'x1', 'x2', 'y1', 'y2', 'cx', 'cy', 'r', 'rx', 'ry', 'width', 'height', 'd', 'points',
  'transform', 'opacity', 'fill-opacity', 'stroke-opacity', 'stroke-width', 'stroke-dasharray', 'stroke-dashoffset',
  'visibility', 'display', 'font-size', 'letter-spacing', 'offset', 'stop-opacity', 'viewBox', 'pathLength',
]);

function safeAnimation(node, target) {
  if (!target || target.namespaceURI !== svgNamespace ||
      !(svgShapes.has(target.localName) || ['svg', 'stop'].includes(target.localName))) return false;
  const name = (node.getAttribute('attributeName') || '').trim();
  if (node.localName === 'animateMotion') return !name;
  if (node.localName === 'animateTransform') return name === 'transform';
  if (visualAttributes.has(name)) return true;
  if (!['fill', 'stroke', 'color', 'stop-color'].includes(name)) return false;
  // Paint can contain URLs. Keep only ordinary colors in every authored keyframe.
  return ['from', 'to', 'by', 'values'].every(attr => {
    const value = node.getAttribute(attr);
    return value === null || value.split(';').every(keyframe => {
      const color = keyframe.trim();
      return color === 'none' || (/^(?:[\w#-]+|(?:rgba?|hsla?|hwb|oklch|oklab|lab|lch|color)\([\w.,%+\s/\-]+\))$/i.test(color) &&
        CSS.supports('color', color));
    });
  });
}

function retainSVGReferences(parsed, identifiers) {
  const allowed = new WeakSet();
  const reusableShapes = new WeakMap();
  for (const node of parsed.querySelectorAll('[id]')) identifiers.set(node.id, identifiers.has(node.id) ? null : node);
  for (const node of parsed.querySelectorAll('use,mpath,animate,animateColor,animateTransform,animateMotion,set')) {
    if (node.namespaceURI !== svgNamespace) {
      node.remove();
      continue;
    }
    const href = node.getAttribute('href'), xlink = node.getAttribute('xlink:href');
    const reference = href ?? xlink;
    let target = null;
    if (reference !== null && (xlink === null || xlink === reference) && /^#[A-Za-z_][\w.:-]{0,127}$/.test(reference)) {
      const item = identifiers.get(reference.slice(1));
      const root = node.ownerSVGElement;
      if (root && item?.namespaceURI === svgNamespace && (item === root || item.ownerSVGElement === root)) target = item;
    }
    if (node.localName === 'use') {
      if (target && !reusableShapes.has(target)) reusableShapes.set(target,
        (svgShapes.has(target.localName) && target.localName !== 'use' || ['symbol', 'defs'].includes(target.localName)) && !target.querySelector('use,foreignObject'));
      if (target && reusableShapes.get(target)) allowed.add(node);
    } else if (node.localName === 'mpath') {
      if (node.parentElement?.localName === 'animateMotion' && target?.localName === 'path') allowed.add(node);
    } else {
      // Removing only href would animate the parent in place of an unverified target.
      if (safeAnimation(node, reference === null ? node.parentElement : target)) allowed.add(node);
      else node.remove();
    }
  }
  return allowed;
}

function rootAttributes(source, tag, identifiers) {
  const opening = new RegExp(`<${tag}\\b(?:[^>"']|"[^"]*"|'[^']*')*>`, 'i').exec(source)?.[0];
  const holder = document.createElement('template');
  holder.innerHTML = (opening ? opening.replace(new RegExp(`^<${tag}\\b`, 'i'), '<div') : '<div>') + '</div>';
  const root = holder.content.firstElementChild;
  // HTML and body are reconstructed around the fragment and participate in document ID lookup.
  if (root.id) identifiers.set(root.id, null);
  root.style.setProperty('overflow', tag === 'html' ? 'auto' : 'visible', 'important');
  root.style.setProperty('height', 'auto', 'important');
  root.style.setProperty('max-height', 'none', 'important');
  if (tag === 'body') root.style.setProperty('min-width', 'min-content', 'important');
  return [...root.attributes]
    .filter(attribute => ['id', 'class', 'lang', 'dir', 'style'].includes(attribute.name.toLowerCase()))
    .map(attribute => ` ${attribute.name}="${escapeHTML(attribute.value)}"`).join('');
}

// Only a single drawing supplies an intrinsic aspect ratio for the preview.
function sceneAspectRatio(parsed) {
  const drawings = parsed.querySelectorAll('svg[viewBox]:not(svg svg, header svg, footer svg, nav svg, button svg, [hidden], [hidden] svg)');
  if (drawings.length !== 1) return null;
  const box = drawings[0].getAttribute('viewBox').trim().split(/[\s,]+/).map(Number);
  if (box.length !== 4 || !box.every(Number.isFinite) || box[2] <= 0 || box[3] <= 0) return null;
  return Math.max(0.25, Math.min(4, box[2] / box[3]));
}

export function safePreview(raw, features) {
  if (exceedsPreviewLimit(raw)) throw new Error('预览超过 1 MiB 上限。');
  const source = previewSource(raw)?.source || raw;
  // Template contents are inert, including resource loading, until sanitized nodes are connected.
  const template = document.createElement('template');
  template.innerHTML = source;
  const parsed = template.content;
  if (features) features.hasScript = !!parsed.querySelector('script');
  parsed
    .querySelectorAll('script,iframe,frame,frameset,object,embed,base,meta,link,form,template,noscript')
    .forEach((node) => node.remove());
  parsed.querySelectorAll('a,area,map').forEach((node) => node.replaceWith(...node.childNodes));
  const identifiers = new Map();
  const htmlAttributes = rootAttributes(source, 'html', identifiers);
  const bodyAttributes = rootAttributes(source, 'body', identifiers);
  const allowedReferences = retainSVGReferences(parsed, identifiers);
  for (const node of parsed.querySelectorAll('*')) {
    for (const attribute of [...node.attributes]) {
      if (['href', 'xlink:href'].includes(attribute.name) && allowedReferences.has(node)) continue;
      if (
        /^on/i.test(attribute.name) ||
        [
          'src',
          'srcset',
          'href',
          'xlink:href',
          'xml:base',
          'action',
          'formaction',
          'ping',
          'poster',
          'background',
          'srcdoc',
          'autofocus',
          'contenteditable',
          'tabindex',
        ].includes(attribute.name.toLowerCase())
      )
        node.removeAttribute(attribute.name);
    }
    if (['button', 'input', 'select', 'textarea'].includes(node.localName)) node.setAttribute('disabled', '');
  }
  if (features) {
    features.sceneRatio = sceneAspectRatio(parsed);
    features.hasCaption = !!parsed.querySelector('header, footer, h1, h2, figcaption, p');
    features.animated = !!parsed.querySelector('animate, animateTransform, animateMotion, animateColor, set') ||
      [...parsed.querySelectorAll('style')].some(style => /@(?:-webkit-)?keyframes\s/i.test(style.textContent));
  }
  const layout = '<style>html{height:auto!important;max-height:none!important;overflow:auto!important}body{height:auto!important;max-height:none!important;min-width:min-content!important;overflow:visible!important}body>svg{display:block}body>svg[viewBox]{max-width:100%;height:auto}html,body{overscroll-behavior:auto}</style>';
  return `<!doctype html><html${htmlAttributes}><head><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'none'; connect-src 'none'; img-src data:; media-src 'none'; style-src 'unsafe-inline'; font-src 'none'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"><meta name="referrer" content="no-referrer"><style>body{margin:16px;font-family:system-ui}svg{max-width:100%}</style></head><body${bodyAttributes}>${template.innerHTML}${layout}</body></html>`;
}

// Reconcile trusted view templates without replacing stable reading and editing nodes.
export function patchView(target, html) {
  const template = document.createElement('template');
  template.innerHTML = html;
  const key = (node) => node.nodeType === 1 ? node.dataset.key || node.dataset.part ||
    (node.matches('input,select') && node.closest('.sample-review') ? node.localName : node.id) || '' : '';
  function patchChildren(parent, incoming) {
    const existing = [...parent.childNodes];
    const used = new Set();
    let cursor = parent.firstChild;
    const nextNodes = [...incoming.childNodes];
    if (parent.nodeType === 1 && parent.matches('.comparison-grid')) {
      nextNodes.sort((a, b) => {
        const position = (node) => { const index = existing.findIndex((old) => key(old) === key(node)); return index < 0 ? existing.length : index; };
        return position(a) - position(b);
      });
    }
    for (const next of nextNodes) {
      const nextKey = key(next);
      const current = existing.find((node) => !used.has(node) && node.nodeType === next.nodeType &&
        (nextKey ? key(node) === nextKey : !key(node) && node.nodeName === next.nodeName));
      if (!current) { parent.insertBefore(next.cloneNode(true), cursor); continue; }
      used.add(current);
      if (current !== cursor) parent.insertBefore(current, cursor);
      cursor = current.nextSibling;
      if (current.nodeType === 3) {
        if (current.nodeValue !== next.nodeValue) current.nodeValue = next.nodeValue;
        continue;
      }
      if (current.nodeType !== 1) continue;
      const field = current.matches('input,select,textarea');
      const fieldValue = field ? current.value : null;
      const preservedClasses = ['expanded', ...(current.matches('.model-result,.sample') ? ['hidden'] : [])].filter((name) => current.classList.contains(name));
      for (const attribute of [...current.attributes]) {
        if (['open', 'style', 'aria-busy'].includes(attribute.name)) continue;
        if (attribute.name === 'srcdoc' && current.matches('iframe[data-inline-preview]')) continue;
        if (!next.hasAttribute(attribute.name)) current.removeAttribute(attribute.name);
      }
      for (const attribute of [...next.attributes]) {
        if (attribute.name === 'open') continue;
        if (current.getAttribute(attribute.name) !== attribute.value) current.setAttribute(attribute.name, attribute.value);
      }
      current.classList.add(...preservedClasses);
      const expandedButton = current.matches('[data-expand-sample]') && current.closest('.sample')?.querySelector('.answer-text.expanded');
      if (expandedButton) current.setAttribute('aria-expanded', 'true');
      else patchChildren(current, next);
      if (field) current.value = fieldValue;
    }
    existing.filter((node) => !used.has(node)).forEach((node) => node.remove());
  }
  patchChildren(target, template.content);
}

export function applyPreviewDimensions(element, features) {
  if (features.sceneRatio) {
    element.style.setProperty('--preview-ratio', String(features.sceneRatio));
    element.style.setProperty('--preview-room', features.hasCaption ? '8rem' : '2rem');
  } else {
    element.style.removeProperty('--preview-ratio');
    element.style.removeProperty('--preview-room');
  }
}

const inlinePreviewDocuments = new WeakMap();
export function hydrateInlinePreviews(container, run) {
  for (const frame of container.querySelectorAll('iframe[data-inline-preview]')) {
    const stage = frame.parentElement;
    const sample = run.samples?.[Number(frame.dataset.inlinePreview) - (run.pruned_samples || 0)];
    const output = sample?.output || '';
    try {
      let features = inlinePreviewDocuments.get(frame);
      if (features?.output !== output) {
        features = { output };
        frame.srcdoc = safePreview(output, features);
        applyPreviewDimensions(stage, features);
        inlinePreviewDocuments.set(frame, features);
      }
      const card = frame.closest('.sample');
      card.querySelector('[data-replay-sample]').hidden = !features.animated;
      card.querySelector('[data-part="script-note"]').hidden = !features.hasScript;
    } catch {
      const source = stage.nextElementSibling;
      if (source?.matches('[data-source-sample]')) source.open = true;
      stage.replaceWith(Object.assign(document.createElement('p'), { className: 'field-note', textContent: '作品预览暂不可用，原文仍可查看和复制。' }));
    }
  }
}

