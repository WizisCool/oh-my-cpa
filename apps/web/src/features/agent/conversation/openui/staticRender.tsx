import { createRoot } from 'react-dom/client';
import { flushSync } from 'react-dom';
import { Renderer } from '@openuidev/react-lang';
import type { McpClientLike } from '@openuidev/react-lang';
import { inertMarkup } from './exportMarkup';
import { omcGenUILibrary } from './library';
import type { OpenUITheme, OpenUIThemeMode } from './theme';
import { OPENUI_TOOL_PROVIDER } from './toolProvider';

export { inertMarkup, isInlineImageURL, sanitizeExportStyle } from './exportMarkup';

/** How long the interface may keep changing - queries answering, charts laying out - before it is taken as drawn. */
const SETTLE_QUIET_MS = 250;
const SETTLE_LIMIT_MS = 8_000;

/** Resolves once the element has stopped changing for a moment, or once the limit passes. */
function settled(element: Element, isBusy: () => boolean): Promise<void> {
  return new Promise(resolve => {
    let quietTimer = 0;
    const finish = () => {
      observer.disconnect();
      window.clearTimeout(quietTimer);
      window.clearTimeout(limitTimer);
      resolve();
    };
    const arm = () => {
      window.clearTimeout(quietTimer);
      quietTimer = window.setTimeout(() => (isBusy() ? arm() : finish()), SETTLE_QUIET_MS);
    };
    const observer = new MutationObserver(arm);
    observer.observe(element, { subtree: true, childList: true, attributes: true, characterData: true });
    const limitTimer = window.setTimeout(finish, SETTLE_LIMIT_MS);
    arm();
  });
}

export interface RenderedInterfaces {
  /** One entry per program, in order; empty where nothing could be drawn. */
  markup: string[];
  /** Chart color variable overrides for the saved document. */
  themeCSS: string;
}

/**
 * Draws OpenUI programs with OMC's native library off screen and reads back self-contained markup.
 */
export async function renderInterfaces(
  programs: readonly string[],
  options: { theme: OpenUITheme; mode: OpenUIThemeMode; width: number },
): Promise<RenderedInterfaces> {
  if (!programs.length) return { markup: [], themeCSS: '' };
  const host = document.createElement('div');
  host.setAttribute('aria-hidden', 'true');
  host.style.cssText = `position:fixed;left:-100000px;top:0;width:${options.width}px;pointer-events:none`;
  document.body.append(host);
  let inFlight = 0;
  const provider: McpClientLike = {
    async callTool(call) {
      inFlight++;
      try {
        return await OPENUI_TOOL_PROVIDER.callTool(call);
      } finally {
        inFlight--;
      }
    },
  };
  const root = createRoot(host);
  try {
    flushSync(() => root.render(
      <div>
        {programs.map((program, index) => (
          <div key={index} data-interface={index}>
            <Renderer response={program} library={omcGenUILibrary} isStreaming={false} toolProvider={provider} />
          </div>
        ))}
      </div>,
    ));
    await settled(host, () => inFlight > 0);
    const markup = programs.map((_, index) => {
      const drawn = host.querySelector(`[data-interface="${index}"]`);
      return drawn?.textContent?.trim() || drawn?.querySelector('svg,img') ? inertMarkup(drawn!) : '';
    });
    const themeCSS = options.theme.series
      .map((color, idx) => `--series-${idx + 1}:${color};`)
      .join('');
    return { markup, themeCSS };
  } finally {
    root.unmount();
    host.remove();
  }
}
