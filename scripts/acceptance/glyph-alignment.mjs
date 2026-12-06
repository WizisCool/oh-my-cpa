/**
 * Verifies the console's cross-platform glyph/text vertical alignment contract on a rendered page.
 *
 * Windows Segoe UI / Segoe UI Variable reserves 776/2048 units above the cap line vs 514/2048
 * below the baseline, whereas macOS SF Pro is nearly symmetric (507 vs 494). Untrimmed labels
 * inside compact controls or beside icons look centred on macOS yet drop visibly low on Windows.
 *
 * Running this invariant against every settled route in `browser-acceptance.mjs` catches any new
 * control or icon+text row that omits `text-box: trim-both cap alphabetic`, lands `.glyph-label`
 * on a `display: inline` element (where `text-box-trim` silently does nothing), or trims a clipped
 * ellipsis label without symmetric descender padding.
 */
export async function auditGlyphAlignment(page) {
  return page.evaluate(() => {
    const violations = [];
    const seen = new Set();
    const record = (key, detail) => {
      if (seen.has(key)) return;
      seen.add(key);
      violations.push(detail);
    };

    const describe = (element) => {
      if (!element) return '';
      const tag = element.tagName.toLowerCase();
      const slot = element.getAttribute('data-slot');
      const classes = [...element.classList].filter((name) => !name.startsWith('__')).slice(0, 3).join('.');
      return `${tag}${slot ? `[${slot}]` : ''}${classes ? `.${classes}` : ''}`;
    };

    const isVisible = (element) => {
      const rect = element.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) return false;
      const style = getComputedStyle(element);
      return style.visibility !== 'hidden' && style.opacity !== '0';
    };

    const isScreenReaderOnly = (element) => {
      if (element.classList.contains('sr-only')) return true;
      const rect = element.getBoundingClientRect();
      return rect.width <= 1 && rect.height <= 1;
    };

    const isGlyph = (element) => {
      if (!element || element.nodeType !== 1) return false;
      const tag = element.tagName.toLowerCase();
      if (tag === 'svg' || tag === 'img') return true;
      if (element.hasAttribute('data-remote-image')) return true;
      if (
        element.classList.contains('omc-icon')
        || element.classList.contains('tag-icon')
        || element.classList.contains('status-label-pip')
        || element.getAttribute('data-slot') === 'button-icon'
      ) {
        return true;
      }
      if ((element.textContent || '').trim() === '') {
        const rect = element.getBoundingClientRect();
        if (rect.width > 0 && rect.width <= 24 && rect.height > 0 && rect.height <= 24) {
          if (element.querySelector('svg, img, [data-remote-image]')) return true;
          const style = getComputedStyle(element);
          if (style.backgroundColor && style.backgroundColor !== 'rgba(0, 0, 0, 0)' && style.backgroundColor !== 'transparent') {
            return true;
          }
        }
      }
      return false;
    };

    const isTrimmed = (style) => style.textBoxTrim === 'trim-both' && style.textBoxEdge === 'cap alphabetic';
    const isClipped = (style) => style.overflowX === 'hidden' || style.overflowY === 'hidden' || style.textOverflow === 'ellipsis';
    const hasSymmetricDescenderPadding = (style) => {
      const top = parseFloat(style.paddingTop) || 0;
      const bottom = parseFloat(style.paddingBottom) || 0;
      return top >= 2 && bottom >= 2 && Math.abs(top - bottom) <= 0.5;
    };

    // 1. Every visible `.glyph-label` must be blockified (not `display: inline`) and trimmed, and
    //    any clipped trimmed label must carry symmetric block padding so descenders/CJK never slice.
    for (const element of document.querySelectorAll('.glyph-label')) {
      if (!isVisible(element) || isScreenReaderOnly(element)) continue;
      const style = getComputedStyle(element);
      if (style.display === 'inline') {
        record(`inline|${describe(element.parentElement)}>${describe(element)}`,
          `glyph-label is display:inline (text-box ignored): ${describe(element.parentElement)} > ${describe(element)} "${(element.textContent || '').trim().slice(0, 24)}"`);
      }
      if (!isTrimmed(style)) {
        record(`untrimmed-gl|${describe(element)}`,
          `glyph-label lost text-box trim: ${describe(element)} (trim=${style.textBoxTrim}, edge=${style.textBoxEdge})`);
      }
      if (isClipped(style) && !hasSymmetricDescenderPadding(style)) {
        record(`clipped|${describe(element.parentElement)}>${describe(element)}`,
          `clipped glyph-label missing symmetric padding-block: ${describe(element.parentElement)} > ${describe(element)} "${(element.textContent || '').trim().slice(0, 24)}"`);
      }
    }

    // 2. Shared single-line primitives and single-line `align-items: center` icon+text rows must
    //    never leave bare text nodes (anonymous flex items) or untrimmed label elements.
    const CONTROL_SELECTOR = '.tag, .status-label, [data-slot="button"]:not([data-icon-only]), [data-slot="tabs-trigger"], [data-slot="segmented-item"], [data-slot="toggle-group-item"], [data-slot="select-trigger"], [data-slot="combobox-trigger"]';
    for (const container of document.querySelectorAll('*')) {
      if (!isVisible(container)) continue;
      const rect = container.getBoundingClientRect();
      if (rect.height > 44) continue;
      const style = getComputedStyle(container);
      if (style.display !== 'flex' && style.display !== 'inline-flex') continue;
      if (style.flexDirection === 'column' || style.flexDirection === 'column-reverse') continue;

      const isSharedControl = container.matches(CONTROL_SELECTOR);
      const directGlyphs = [];
      const directBareText = [];
      const directTextElements = [];

      for (const node of container.childNodes) {
        if (node.nodeType === 3) {
          const text = (node.textContent || '').trim();
          if (text.length > 0) directBareText.push(text);
        } else if (node.nodeType === 1) {
          if (!isVisible(node) || isScreenReaderOnly(node)) continue;
          if (isGlyph(node)) {
            directGlyphs.push(node);
          } else if ((node.textContent || '').trim().length > 0) {
            directTextElements.push(node);
          }
        }
      }

      const isIconRow = directGlyphs.length > 0 && style.alignItems === 'center';
      if (!isSharedControl && !isIconRow) continue;
      if (directBareText.length === 0 && directTextElements.length === 0) continue;

      if (directBareText.length > 0) {
        record(`bare|${describe(container)}`,
          `bare text node inside flex ${isSharedControl ? 'control' : 'icon row'}: ${describe(container)} "${directBareText[0].slice(0, 24)}"`);
      }

      for (const child of directTextElements) {
        const childStyle = getComputedStyle(child);
        const childRect = child.getBoundingClientRect();
        if (childRect.height > 32) continue;
        // Nested flex/grid rows and composite wrappers are checked at their own level.
        if (childStyle.display === 'flex' || childStyle.display === 'inline-flex' || childStyle.display === 'grid' || childStyle.display === 'inline-grid') continue;
        // Skip wrappers whose own text lives inside an already-trimmed block child (e.g. breadcrumb `<li><span class="app-breadcrumb-current">`).
        if (child.children.length > 0 && [...child.children].every((sub) => isTrimmed(getComputedStyle(sub)))) continue;
        // Skip containers holding nested controls, inputs, tags or status labels.
        if (child.querySelector('button, input, select, textarea, .tag, .status-label')) continue;
        // Skip non-label unit/meta siblings in generic toolbars or field rows unless the element is a shared control.
        if (!isSharedControl && (container.classList.contains('toolbar-end') || container.classList.contains('panel-title-extra') || container.classList.contains('settings-number-control'))) continue;
        // Skip native form controls (trimming `<input>` clips descenders inside its shadow editor).
        if (child.tagName === 'INPUT' || child.tagName === 'TEXTAREA' || child.tagName === 'SELECT') continue;

        if (!isTrimmed(childStyle)) {
          record(`untrimmed|${describe(container)}>${describe(child)}`,
            `untrimmed label in ${isSharedControl ? 'control' : 'icon row'}: ${describe(container)} > ${describe(child)} "${(child.textContent || '').trim().slice(0, 24)}"`);
        } else if (isClipped(childStyle) && !hasSymmetricDescenderPadding(childStyle)) {
          record(`clipped-child|${describe(container)}>${describe(child)}`,
            `clipped trimmed label missing symmetric padding-block: ${describe(container)} > ${describe(child)} "${(child.textContent || '').trim().slice(0, 24)}"`);
        }
      }
    }

    return violations;
  });
}
