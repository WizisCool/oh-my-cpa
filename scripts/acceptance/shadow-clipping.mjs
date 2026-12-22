/**
 * Verifies the console's outset edge-shadow clipping contract on a rendered page.
 *
 * OMC draws card, panel, control and selection edges with outset box-shadows
 * (`0 0 0 1px var(--edge-ring)`, `--shadow-raised`, `--shadow-selected`, `--shadow-focus`, …).
 * Any ancestor that activates paint containment (`content-visibility: auto`,
 * `contain: paint|strict|content`) or clips overflow (`overflow-x/y: hidden|clip|auto|scroll`)
 * without sufficient inner clearance slices off those 1px rings, leaving missing borders and
 * floating corner stubs.
 *
 * Running this invariant against every settled route in `browser-acceptance.mjs` catches any new
 * wrapper or scroll container that clips descendant edge shadows before it can reach `main`.
 */
export async function auditShadowClipping(page) {
  return page.evaluate(async () => {
    const TOLERANCE = 0.25;
    const violations = [];
    const seen = new Set();

    const parseOutsetShadowReach = (raw) => {
      const reach = { left: 0, right: 0, top: 0, bottom: 0 };
      if (!raw || raw === 'none') return reach;

      let depth = 0;
      let start = 0;
      for (let index = 0; index <= raw.length; index += 1) {
        const ch = raw[index];
        if (ch === '(') depth += 1;
        else if (ch === ')') depth -= 1;
        else if ((ch === ',' && depth === 0) || index === raw.length) {
          const part = raw.slice(start, index).trim();
          start = index + 1;
          if (!part || /\binset\b/i.test(part)) continue;

          const colorMatch = part.match(/(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\([^)]*\)/i);
          if (colorMatch) {
            const color = colorMatch[0];
            let alpha = 1;
            const commaAlpha = color.match(/rgba?\(\s*[^,]+,\s*[^,]+,\s*[^,]+,\s*([\d.]+%?)\s*\)/i);
            const slashAlpha = color.match(/\/\s*([\d.]+%?)\s*\)/);
            const rawAlpha = commaAlpha?.[1] ?? slashAlpha?.[1];
            if (rawAlpha !== undefined) {
              alpha = rawAlpha.endsWith('%') ? parseFloat(rawAlpha) / 100 : parseFloat(rawAlpha);
            }
            if (Number.isFinite(alpha) && alpha <= 0.005) continue;
          } else if (/\btransparent\b/i.test(part)) {
            continue;
          }

          const withoutColor = part
            .replace(/(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\([^)]*\)/gi, '')
            .replace(/\b(?:inset|transparent)\b/gi, '')
            .trim();
          const lengths = withoutColor
            .split(/\s+/)
            .filter((token) => /^-?(?:\d+\.?\d*|\.\d+)(?:px)?$/i.test(token))
            .map((token) => parseFloat(token));
          if (lengths.length < 4) continue;

          const [offsetX, offsetY, , spread] = lengths;
          if (!(spread > 0)) continue;
          reach.left = Math.max(reach.left, spread - offsetX);
          reach.right = Math.max(reach.right, spread + offsetX);
          reach.top = Math.max(reach.top, spread - offsetY);
          reach.bottom = Math.max(reach.bottom, spread + offsetY);
        }
      }
      return reach;
    };

    const describe = (element) => {
      if (!element) return '';
      const tag = element.tagName.toLowerCase();
      const id = element.id ? `#${element.id}` : '';
      const slot = element.getAttribute('data-slot');
      const classes = [...element.classList]
        .filter((name) => !name.startsWith('__'))
        .slice(0, 3)
        .join('.');
      return `${tag}${id}${slot ? `[${slot}]` : ''}${classes ? `.${classes}` : ''}`;
    };

    const paintContainmentReasons = (style) => {
      const reasons = [];
      if (style.contentVisibility === 'auto' || style.contentVisibility === 'hidden') {
        reasons.push(`content-visibility:${style.contentVisibility}`);
      }
      const contain = style.contain || '';
      if (/\b(paint|strict|content)\b/.test(contain)) {
        reasons.push(`contain:${contain}`);
      }
      return reasons;
    };

    const overflowReason = (style, axis) => {
      const value = axis === 'x' ? style.overflowX : style.overflowY;
      return value === 'hidden' || value === 'clip' || value === 'auto' || value === 'scroll'
        ? `overflow-${axis}:${value}`
        : null;
    };

    const createsFixedContainingBlock = (style) => (
      (style.transform && style.transform !== 'none')
      || (style.perspective && style.perspective !== 'none')
      || (style.filter && style.filter !== 'none')
      || (style.backdropFilter && style.backdropFilter !== 'none')
      || /\b(paint|layout|strict|content)\b/.test(style.contain || '')
      || style.contentVisibility === 'auto'
      || style.contentVisibility === 'hidden'
    );

    const scan = () => {
      for (const el of document.querySelectorAll('*')) {
        if (el.closest('.route-cached-view.is-inactive')) continue;
        const style = getComputedStyle(el);
        if (style.display === 'none' || style.visibility === 'hidden' || parseFloat(style.opacity) === 0) continue;

        const need = parseOutsetShadowReach(style.boxShadow);
        if (need.left <= 0 && need.right <= 0 && need.top <= 0 && need.bottom <= 0) continue;

        const rect = el.getBoundingClientRect();
        if (rect.width < 4 || rect.height < 4) continue;

        const isFixed = style.position === 'fixed';
        const isAbsolute = style.position === 'absolute';
        const offsetParent = isAbsolute ? el.offsetParent : null;
        let reachedFixedCB = !isFixed;
        let reachedOffsetParent = !isAbsolute || !offsetParent;
        let passedScrollX = false;
        let passedScrollY = false;

        let anc = el.parentElement;
        while (anc && anc !== document.documentElement && anc !== document.body) {
          const aStyle = getComputedStyle(anc);
          if (!reachedFixedCB) {
            if (!createsFixedContainingBlock(aStyle)) {
              anc = anc.parentElement;
              continue;
            }
            reachedFixedCB = true;
          }
          if (anc === offsetParent) reachedOffsetParent = true;

          const paintReasons = paintContainmentReasons(aStyle);
          const hasPaintContainment = paintReasons.length > 0;
          // Overflow only clips a `position: absolute` descendant once the walk reaches its
          // containing block; paint containment always establishes a containing block and clips.
          const canOverflowClip = !isAbsolute || reachedOffsetParent || hasPaintContainment;

          const ovX = canOverflowClip ? overflowReason(aStyle, 'x') : null;
          const ovY = canOverflowClip ? overflowReason(aStyle, 'y') : null;

          const xReasons = passedScrollX ? [] : [...paintReasons, ...(ovX ? [ovX] : [])];
          const yReasons = passedScrollY ? [] : [...paintReasons, ...(ovY ? [ovY] : [])];

          const isScrollX = canOverflowClip
            && (aStyle.overflowX === 'auto' || aStyle.overflowX === 'scroll')
            && anc.scrollWidth > anc.clientWidth;
          const isScrollY = canOverflowClip
            && (aStyle.overflowY === 'auto' || aStyle.overflowY === 'scroll')
            && anc.scrollHeight > anc.clientHeight;

          if (xReasons.length > 0 || yReasons.length > 0) {
            const aRect = anc.getBoundingClientRect();
            const bLeft = parseFloat(aStyle.borderLeftWidth) || 0;
            const bTop = parseFloat(aStyle.borderTopWidth) || 0;
            const clipLeft = aRect.left + bLeft;
            const clipRight = clipLeft + anc.clientWidth;
            const clipTop = aRect.top + bTop;
            const clipBottom = clipTop + anc.clientHeight;
            const clippedSides = [];

            if (xReasons.length > 0) {
              if (isScrollX) {
                const contentLeft = (rect.left - clipLeft) + anc.scrollLeft;
                const contentRightDist = anc.scrollWidth - ((rect.right - clipLeft) + anc.scrollLeft);
                if (need.left > 0 && contentLeft < need.left - TOLERANCE) {
                  clippedSides.push(`left(scrollGap=${contentLeft.toFixed(1)}<${need.left.toFixed(1)})`);
                }
                if (need.right > 0 && contentRightDist < need.right - TOLERANCE) {
                  clippedSides.push(`right(scrollGap=${contentRightDist.toFixed(1)}<${need.right.toFixed(1)})`);
                }
              } else if (rect.right > clipLeft + 1 && rect.left < clipRight - 1) {
                const gapLeft = rect.left - clipLeft;
                const gapRight = clipRight - rect.right;
                if (need.left > 0 && gapLeft < need.left - TOLERANCE) {
                  clippedSides.push(`left(gap=${gapLeft.toFixed(1)}<${need.left.toFixed(1)})`);
                }
                if (need.right > 0 && gapRight < need.right - TOLERANCE) {
                  clippedSides.push(`right(gap=${gapRight.toFixed(1)}<${need.right.toFixed(1)})`);
                }
              }
            }

            if (yReasons.length > 0) {
              if (isScrollY) {
                const contentTop = (rect.top - clipTop) + anc.scrollTop;
                const contentBottomDist = anc.scrollHeight - ((rect.bottom - clipTop) + anc.scrollTop);
                if (need.top > 0 && contentTop < need.top - TOLERANCE) {
                  clippedSides.push(`top(scrollGap=${contentTop.toFixed(1)}<${need.top.toFixed(1)})`);
                }
                if (need.bottom > 0 && contentBottomDist < need.bottom - TOLERANCE) {
                  clippedSides.push(`bottom(scrollGap=${contentBottomDist.toFixed(1)}<${need.bottom.toFixed(1)})`);
                }
              } else if (rect.bottom > clipTop + 1 && rect.top < clipBottom - 1) {
                const gapTop = rect.top - clipTop;
                const gapBottom = clipBottom - rect.bottom;
                if (need.top > 0 && gapTop < need.top - TOLERANCE) {
                  clippedSides.push(`top(gap=${gapTop.toFixed(1)}<${need.top.toFixed(1)})`);
                }
                if (need.bottom > 0 && gapBottom < need.bottom - TOLERANCE) {
                  clippedSides.push(`bottom(gap=${gapBottom.toFixed(1)}<${need.bottom.toFixed(1)})`);
                }
              }
            }

            if (clippedSides.length > 0) {
              const reasons = [...new Set([...xReasons, ...yReasons])];
              const key = `${describe(el)}<<${describe(anc)}:${clippedSides.map((s) => s.split('(')[0]).join(',')}`;
              if (!seen.has(key)) {
                seen.add(key);
                violations.push(
                  `${describe(el)} clipped by ${describe(anc)} (${reasons.join(', ')}): ${clippedSides.join(', ')}`,
                );
              }
            }
          }

          // Only an actively scrolling axis shifts descendant rects into scroll-content space; a
          // non-overflowing `overflow: auto` container must not hide outer clippers above it.
          if (isScrollX) passedScrollX = true;
          if (isScrollY) passedScrollY = true;
          if (passedScrollX && passedScrollY) break;
          anc = anc.parentElement;
        }
      }
    };

    const scroller = document.querySelector('[data-scroll-root]') || document.querySelector('.app-content');
    const savedScrollTop = scroller ? scroller.scrollTop : 0;
    const nextFrame = () => new Promise((resolve) => requestAnimationFrame(() => resolve()));

    try {
      scan();
      if (scroller) {
        const maxScroll = scroller.scrollHeight - scroller.clientHeight;
        if (maxScroll > 100) {
          for (const fraction of [0.5, 1]) {
            scroller.scrollTop = Math.round(maxScroll * fraction);
            await nextFrame();
            scan();
          }
        }
      }
    } finally {
      if (scroller) scroller.scrollTop = savedScrollTop;
    }

    return violations;
  });
}
