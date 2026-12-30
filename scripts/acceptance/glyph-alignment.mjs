/**
 * Verifies the console's cross-platform glyph/text vertical alignment contract on a rendered page.
 *
 * Windows Segoe UI / Segoe UI Variable reserves 776/2048 units above the cap line vs 514/2048
 * below the baseline, whereas macOS SF Pro is nearly symmetric (507 vs 494). Untrimmed labels
 * inside compact controls or beside icons look centred on macOS yet drop visibly low on Windows,
 * and `align-items: flex-start` / `baseline` rows that omit `.glyph-lead` or keep `.is-clipped`
 * padding push icons visibly above the first line of text in every browser.
 *
 * Running this invariant against every settled route in `browser-acceptance.mjs` catches any new
 * control or icon+text row that omits `text-box: trim-both cap alphabetic`, lands `.glyph-label`
 * on a `display: inline` element (where `text-box-trim` silently does nothing), trims a clipped
 * ellipsis label without symmetric descender padding, leaves `.is-clipped` padding on an
 * unclipped top-aligned label, or misaligns a leading/trailing glyph from its text's first-line
 * cap-band centre.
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

    const isInteractive = (element) => {
      if (!element || element.nodeType !== 1) return false;
      const tag = element.tagName.toLowerCase();
      if (tag === 'button' || tag === 'a' || tag === 'input' || tag === 'select' || tag === 'textarea') return true;
      return element.querySelector('button, a, input, select, textarea') !== null;
    };

    const isGlyph = (element) => {
      if (!element || element.nodeType !== 1) return false;
      if (isInteractive(element)) return false;
      const tag = element.tagName.toLowerCase();
      if (tag === 'svg' || tag === 'img') return true;
      if (element.hasAttribute('data-remote-image')) return true;
      if (
        element.classList.contains('omc-icon')
        || element.classList.contains('tag-icon')
        || element.classList.contains('panel-title-icon')
        || element.classList.contains('glyph-lead')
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

    const canvas = document.createElement('canvas');
    const ctx = canvas.getContext('2d');
    const metricsCache = new Map();
    const getFontMetrics = (style) => {
      const key = `${style.fontStyle}|${style.fontWeight}|${style.fontSize}|${style.fontFamily}`;
      if (metricsCache.has(key)) return metricsCache.get(key);
      ctx.font = `${style.fontStyle} ${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
      const measured = ctx.measureText('H');
      const result = {
        fontAscent: measured.fontBoundingBoxAscent,
        fontDescent: measured.fontBoundingBoxDescent,
        capHeight: measured.actualBoundingBoxAscent,
      };
      metricsCache.set(key, result);
      return result;
    };

    const getGlyphBox = (element) => {
      const inner = element.querySelector('svg, img');
      const target = inner && isVisible(inner) ? inner : element;
      return target.getBoundingClientRect();
    };

    const measureFirstLineCapCenter = (element) => {
      const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
      let textNode = null;
      while ((textNode = walker.nextNode())) {
        if ((textNode.textContent || '').trim().length > 0) {
          const parent = textNode.parentElement;
          if (parent && isVisible(parent) && !isScreenReaderOnly(parent)) {
            const raw = textNode.textContent || '';
            const firstIdx = raw.search(/\S/);
            const range = document.createRange();
            range.setStart(textNode, firstIdx);
            range.setEnd(textNode, Math.min(raw.length, firstIdx + 6));
            const rects = range.getClientRects();
            if (!rects.length) return null;
            const firstRect = rects[0];
            const style = getComputedStyle(parent);
            const metrics = getFontMetrics(style);
            const padTop = parseFloat(style.paddingTop) || 0;
            const padBottom = parseFloat(style.paddingBottom) || 0;
            const borderTop = parseFloat(style.borderTopWidth) || 0;
            const borderBottom = parseFloat(style.borderBottomWidth) || 0;
            const parentRect = parent.getBoundingClientRect();
            const contentHeight = parentRect.height - padTop - padBottom - borderTop - borderBottom;
            if (isTrimmed(style) && metrics.capHeight > 0 && contentHeight <= metrics.capHeight * 1.6) {
              return parentRect.top + borderTop + padTop + contentHeight / 2;
            }
            const totalFont = metrics.fontAscent + metrics.fontDescent;
            const baselineY = totalFont > 0
              ? firstRect.top + firstRect.height * (metrics.fontAscent / totalFont)
              : (firstRect.top + firstRect.bottom) / 2;
            return baselineY - metrics.capHeight / 2;
          }
        }
      }
      return null;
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
      const style = getComputedStyle(container);
      const isFlex = style.display === 'flex' || style.display === 'inline-flex';
      const isGrid = style.display === 'grid' || style.display === 'inline-grid';
      if (!isFlex && !isGrid) continue;
      if (isFlex && (style.flexDirection === 'column' || style.flexDirection === 'column-reverse')) continue;

      if (isFlex && rect.height <= 44) {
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
        if ((isSharedControl || isIconRow) && (directBareText.length > 0 || directTextElements.length > 0)) {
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
            // Skip wrappers whose own text lives inside an already-trimmed block child.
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
      }

      // 3. Geometric alignment: in any row-oriented flex/grid container (including `flex-start`
      //    and `baseline`), every visible decorative/leading glyph beside a text sibling must sit
      //    centred on the first line's cap band (within 1.5px).
      if (container.classList.contains('toolbar-end') || container.classList.contains('panel-title-extra') || container.classList.contains('settings-number-control')) {
        continue;
      }
      const visibleChildren = [...container.children].filter((child) => isVisible(child) && !isScreenReaderOnly(child));
      if (visibleChildren.length < 2) continue;

      for (let i = 0; i < visibleChildren.length; i += 1) {
        const glyph = visibleChildren[i];
        if (!isGlyph(glyph)) continue;
        const glyphBox = getGlyphBox(glyph);
        if (glyphBox.width <= 0 || glyphBox.height <= 0 || glyphBox.width > 24 || glyphBox.height > 24) continue;
        const adjacent = [visibleChildren[i + 1], visibleChildren[i - 1]].filter(
          (sibling) => sibling && !isGlyph(sibling) && !isInteractive(sibling) && (sibling.textContent || '').trim().length > 0,
        );
        for (const textSibling of adjacent) {
          if (textSibling.querySelector('button, input, select, textarea, .tag, .status-label')) continue;
          const siblingBox = textSibling.getBoundingClientRect();
          // Skip siblings that wrapped onto another row or overlap horizontally.
          if (Math.abs(glyphBox.top - siblingBox.top) > 24) continue;
          if (glyphBox.right > siblingBox.left + 4 && siblingBox.right > glyphBox.left + 4) continue;

          const glyphCenterY = (glyphBox.top + glyphBox.bottom) / 2;
          // An icon intentionally centred on a multi-part vertical stack (title + subtitle)
          // aligns to the stack's midpoint rather than to line 1; never exempt a single wrapped
          // label element, whose icon must stay aligned to its first line.
          const visibleSubChildren = [...textSibling.children].filter((child) => isVisible(child) && !isScreenReaderOnly(child));
          const isMultiPartStack = !textSibling.classList.contains('glyph-label') && visibleSubChildren.length >= 2;
          if (style.alignItems === 'center' && isMultiPartStack && siblingBox.height > 28 && Math.abs(glyphCenterY - (siblingBox.top + siblingBox.bottom) / 2) <= 1.5) {
            continue;
          }
          const capCenterY = measureFirstLineCapCenter(textSibling);
          if (capCenterY === null) continue;
          const delta = glyphCenterY - capCenterY;
          if (Math.abs(delta) > 1.5) {
            record(
              `geom|${describe(container)}|${describe(glyph)}|${describe(textSibling)}`,
              `glyph misaligned from first-line cap centre by ${delta.toFixed(2)}px (${style.alignItems}): ${describe(container)} > ${describe(glyph)} beside ${describe(textSibling)} "${(textSibling.textContent || '').trim().slice(0, 24)}"`,
            );
          }
        }
      }
    }

    return violations;
  });
}
