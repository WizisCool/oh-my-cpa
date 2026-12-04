import React, { useEffect, useRef } from 'react';
import { currentFontStack } from '../../../shared/theme/fontLibrary';
import { TEXT } from '../../../shared/theme/typography';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import Editor, { loader, type OnMount } from '@monaco-editor/react';
import * as monaco from 'monaco-editor';
import YamlWorker from 'monaco-yaml/yaml.worker.js?worker';
import 'monaco-editor/esm/vs/features/find/register.js';
// The slim editor build registers no icon font of its own: every widget glyph (find, folding,
// suggest) is a codicon, and without this the widgets render empty boxes.
import 'monaco-editor/esm/vs/features/codicon/register.js';
import 'monaco-editor/esm/vs/editor/contrib/format/browser/formatActions.js';
import 'monaco-editor/esm/vs/editor/contrib/folding/browser/folding.js';
import 'monaco-editor/esm/vs/editor/contrib/bracketMatching/browser/bracketMatching.js';
import 'monaco-editor/esm/vs/editor/contrib/wordHighlighter/browser/wordHighlighter.js';
import 'monaco-editor/esm/vs/editor/contrib/comment/browser/comment.js';
import 'monaco-editor/esm/vs/editor/contrib/suggest/browser/suggestInlineCompletions.js';
import { conf as yamlConf, language as yamlLanguage } from 'monaco-editor/esm/vs/languages/definitions/yaml/yaml.js';
import { configureMonacoYaml, type MonacoYaml } from 'monaco-yaml';
import { parseDocument } from 'yaml';
import type { ResolvedPalette, ThemeMode, ThemePalette } from '../../../shared/theme/palette';
import { contrastRatio, oklchLightness, relativeLuminance, withLightness } from '../../../shared/theme/colorMath';
import { CodeLinesPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import './config.css';

// ── Configure Local Monaco Environment (Bundled Workers) ─────────────────────
if (typeof window !== 'undefined') {
  window.MonacoEnvironment = {
    getWorker(_moduleId: unknown, label: string) {
      if (label === 'yaml') {
        return new YamlWorker();
      }
      return new Worker(
        new URL('monaco-editor/esm/vs/editor/editor.worker.js', import.meta.url),
        { type: 'module' }
      );
    },
  };
}

loader.config({ monaco });

let monacoYamlInstance: MonacoYaml | null = null;

const withAlpha = (hex: string, alpha: string) => `${hex}${alpha}`;

function ensureMonacoConfigured() {
  // Explicitly register YAML language & Monarch tokenizer
  const registeredLanguages = monaco.languages.getLanguages();
  if (!registeredLanguages.some((lang) => lang.id === 'yaml')) {
    monaco.languages.register({
      id: 'yaml',
      extensions: ['.yaml', '.yml'],
      aliases: ['YAML', 'yaml', 'YML', 'yml'],
      mimetypes: ['application/x-yaml', 'text/x-yaml'],
    });
  }
  monaco.languages.setMonarchTokensProvider('yaml', yamlLanguage);
  monaco.languages.setLanguageConfiguration('yaml', yamlConf);

  if (!monacoYamlInstance) {
    monacoYamlInstance = configureMonacoYaml({
      ...monaco,
      editor: {
        ...monaco.editor,
        createWebWorker: ({ createData }: { createData?: unknown }) => {
          const worker = new YamlWorker();
          // monaco-worker-manager still uses the two-stage legacy bootstrap. Deliver its
          // startup signal and settings before Monaco 0.56 starts the worker RPC protocol.
          worker.postMessage(null);
          worker.postMessage(createData);
          return monaco.editor.createWebWorker({ worker });
        },
      },
    }, {
      enableSchemaRequest: false, // Keep schema resolution local; do not fetch remote schemas
      validate: false,
      format: { enable: true },
      hover: true,
      completion: true,
      yamlVersion: '1.2',
    });
  }
}

/**
 * Monaco's YAML token rules, one set per editor background.
 *
 * Independent of the console's palette on purpose: these are *syntax* colours - a key, a string, a
 * number - and a syntax hue carries no verdict and no layer, so it is not a theme token, and deriving
 * eighteen of them from nine palette tokens would be inventing a relationship that does not exist.
 *
 * They are selected by the **editor background's own lightness**, not by the console's mode. The two were
 * the same thing while every palette was hand-tuned, and they stopped being the same thing the moment an
 * operator could author one: a dark-mode palette with a light page is a legal palette, and choosing the
 * pastel rules for it would draw pale text on a pale field. Keyed on the background, the rule set follows
 * the surface it is read against.
 */
const MONACO_TOKEN_RULES: Record<ThemeMode, monaco.editor.ITokenThemeRule[]> = {
  dark: [
    { token: 'comment', foreground: '7F858A', fontStyle: 'italic' },
    { token: 'comment.yaml', foreground: '7F858A', fontStyle: 'italic' },
    { token: 'type', foreground: '79A8D8' }, // YAML keys (host:, port:, ...)
    { token: 'type.yaml', foreground: '79A8D8' },
    { token: 'string', foreground: 'B7A7D8' },
    { token: 'string.yaml', foreground: 'B7A7D8' },
    { token: 'number', foreground: '72A7A0' },
    { token: 'number.yaml', foreground: '72A7A0' },
    { token: 'keyword', foreground: 'C58FB0' }, // true, false, null
    { token: 'keyword.yaml', foreground: 'C58FB0' },
    { token: 'operators', foreground: 'A6A3A1' },
    { token: 'operators.yaml', foreground: 'A6A3A1' },
    { token: 'delimiter', foreground: 'A6A3A1' },
    { token: 'delimiter.bracket', foreground: 'A6A3A1' },
    { token: 'delimiter.square', foreground: 'A6A3A1' },
    { token: 'tag', foreground: 'A890D0' },
    { token: 'namespace', foreground: 'A890D0' },
    { token: 'attribute.name', foreground: '79A8D8' },
  ],
  light: [
    { token: 'comment', foreground: '6E7378', fontStyle: 'italic' },
    { token: 'comment.yaml', foreground: '6E7378', fontStyle: 'italic' },
    { token: 'type', foreground: '185FA5' },
    { token: 'type.yaml', foreground: '185FA5' },
    { token: 'string', foreground: '5D4B8B' },
    { token: 'string.yaml', foreground: '5D4B8B' },
    { token: 'number', foreground: '1B7F75' },
    { token: 'number.yaml', foreground: '1B7F75' },
    { token: 'keyword', foreground: '8E3E6F' },
    { token: 'keyword.yaml', foreground: '8E3E6F' },
    { token: 'operators', foreground: '4F4D4B' },
    { token: 'operators.yaml', foreground: '4F4D4B' },
    { token: 'delimiter', foreground: '4F4D4B' },
    { token: 'delimiter.bracket', foreground: '4F4D4B' },
    { token: 'delimiter.square', foreground: '4F4D4B' },
    { token: 'tag', foreground: '6B4699' },
    { token: 'namespace', foreground: '6B4699' },
    { token: 'attribute.name', foreground: '185FA5' },
  ],
};

/**
 * defineMonacoTheme registers one resolved palette with Monaco under its own id.
 *
 * Called for the palette in force rather than for every palette at load: a palette's colours are
 * derived at runtime, so an operator's own palette has no id to define ahead of time, and the six
 * built-ins no longer need six definitions to exist before anyone asks for them.
 */
export function defineMonacoTheme(id: string, palette: ThemePalette, mode: ThemeMode): void {
  const editorBackground = editorBackgroundFor(palette, mode);
  // The nearer hand-picked step is the starting point; the fit below is the guarantee. `base` and the rest
  // of the colours follow the mode, which is what decides the editor's own chrome and its inherited
  // defaults.
  const rulesFor = relativeLuminance(editorBackground) < DARK_BACKGROUND_LUMINANCE ? 'dark' : 'light';
  monaco.editor.defineTheme(id, {
    base: mode === 'dark' ? 'vs-dark' : 'vs',
    inherit: true,
    rules: MONACO_TOKEN_RULES[rulesFor].map((rule) => ({
      ...rule,
      foreground: fitSyntaxColor(rule.foreground as string, editorBackground).replace('#', '').toUpperCase(),
    })),
    colors: monacoColors(palette, mode),
  });
}

/**
 * The luminance below which an editor background counts as dark.
 *
 * 0.18 is the usual mid-point for this decision and it is deliberately not 0.5: a mid-grey field carries
 * dark text comfortably, so treating it as dark would pick the pastel rules for a surface they are not
 * legible on.
 */
const DARK_BACKGROUND_LUMINANCE = 0.18;

/**
 * The contrast every syntax colour must clear against the editor background.
 *
 * 4.5:1 - the console's floor for text, which syntax is - and the shipped palettes meet it as a rule
 * rather than by luck: measured across the six, the tightest colour is OMC Light's comment at 4.44:1, so
 * the fit moves that one step and leaves the other seventeen as they were designed.
 */
const SYNTAX_CONTRAST_FLOOR = 4.5;

/**
 * fitSyntaxColor moves a syntax hue along its own lightness until it is legible on the given field.
 *
 * The two hand-picked rule sets assume the field matches the mode, which was true while every palette
 * was hand-tuned and stopped being true once palettes are authored: an operator can put a mid-grey page
 * behind dark mode, and there the grey comment step reads 1.07:1 - invisible, not merely quiet. The
 * *hues* are still not theme tokens (a key is blue, a string is lavender, and none of that is a
 * relationship the palette knows about), but their lightness is a property of the field they are drawn
 * on, so this adapts the step rather than inventing eighteen palette-derived colours.
 *
 * It moves toward whichever end of the scale the field leaves more room for, which is the direction that
 * reaches the floor in the fewest steps and the one a colour picked for that field would have taken.
 */
function fitSyntaxColor(hue: string, background: string): string {
  if (contrastRatio(hue, background) >= SYNTAX_CONTRAST_FLOOR) return hue;
  const towardLight = contrastRatio('#ffffff', background) >= contrastRatio('#000000', background);
  let lightness = oklchLightness(hue);
  for (let step = 0; step < MAX_SYNTAX_FIT_STEPS; step += 1) {
    lightness = Math.min(1, Math.max(0, lightness + (towardLight ? SYNTAX_FIT_STEP : -SYNTAX_FIT_STEP)));
    const candidate = withLightness(hue, lightness);
    if (contrastRatio(candidate, background) >= SYNTAX_CONTRAST_FLOOR) return candidate;
    if (lightness === 0 || lightness === 1) return candidate;
  }
  return hue;
}

/** Below the threshold at which a syntax colour's step can be told from its neighbour. */
const SYNTAX_FIT_STEP = 0.01;
/** Reaches either end of the scale from any starting lightness. */
const MAX_SYNTAX_FIT_STEPS = 120;

/**
 * The fill the editor itself paints.
 *
 * The editor sits inside a `var(--bg)` shell. The shipped dark theme used `bg` for the editor itself and
 * `surface` for the active line; keep that relationship for every palette rather than swapping the two
 * surfaces. Named once because two things read it: the colours below and the choice of token rules.
 */
function editorBackgroundFor(palette: ThemePalette, mode: 'dark' | 'light'): string {
  return mode === 'dark' ? palette.bg : palette.surface;
}

function monacoColors(palette: ThemePalette, mode: 'dark' | 'light'): Record<string, string> {
  const editorBackground = editorBackgroundFor(palette, mode);
  const lineHighlight = mode === 'dark' ? palette.surface : palette.bg;
  return {
    'editor.background': editorBackground,
    'editor.foreground': palette.fg,
    'editorLineNumber.foreground': palette.meta,
    'editorLineNumber.activeForeground': palette.fg,
    'editor.lineHighlightBackground': lineHighlight,
    'editor.selectionBackground': withAlpha(palette.border, '80'),
    'editorCursor.foreground': palette.fg,
    'editorWhitespace.foreground': palette.border,
    'editorIndentGuide.background': palette.borderSoft,
    'editorIndentGuide.activeBackground': palette.border,
    'editorGutter.background': editorBackground,
    'editorWidget.background': palette.elevated,
    'editorWidget.border': palette.border,
    'input.background': palette.bg,
    'input.border': palette.border,
    'input.foreground': palette.fg,
    'minimap.background': editorBackground,
    'minimapSlider.background': withAlpha(palette.meta, '40'),
    'minimapSlider.hoverBackground': withAlpha(palette.muted, '60'),
    'minimapSlider.activeBackground': withAlpha(palette.fg2, '80'),
    'scrollbarSlider.background': withAlpha(palette.meta, '40'),
    'scrollbarSlider.hoverBackground': withAlpha(palette.muted, '60'),
    'scrollbarSlider.activeBackground': withAlpha(palette.fg2, '80'),
    'editorOverviewRuler.border': '#00000000',
  };
}

ensureMonacoConfigured();

export interface YamlSourceEditorRef {
  formatDocument: () => Promise<void>;
  find: () => void;
  focus: () => void;
}

export interface YamlSourceEditorProps {
  value: string;
  onChange: (value: string) => void;
  loadingText: string;
  onSave?: () => void;
  wordWrap?: 'on' | 'off';
  theme: Pick<ResolvedPalette, 'id' | 'mode' | 'palette'>;
  editorRef?: React.MutableRefObject<YamlSourceEditorRef | null>;
}

export const YamlSourceEditor: React.FC<YamlSourceEditorProps> = ({
  value,
  onChange,
  loadingText,
  onSave,
  wordWrap,
  theme,
  editorRef,
}) => {
  const innerEditorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const onSaveRef = useRef(onSave);
  onSaveRef.current = onSave;
  // The hook is read here rather than the options below being styled by CSS, because these are the
  // editor's own options: Monaco owns wrapping and gutters internally, so CSS cannot configure
  // those behaviours or turn off its minimap.
  const isNarrowEditor = useIsPhoneViewport();

  // Registered in a layout effect rather than at module load: the palette in force is only known
  // once a preference has been read, and an operator's own palette has no id to pre-define. Monaco
  // creates the editor after its loader resolves, which is later than this runs, so the theme is
  // always defined before the first paint of the editor.
  React.useLayoutEffect(() => {
    defineMonacoTheme(theme.id, theme.palette, theme.mode);
    monaco.editor.setTheme(theme.id);
  }, [theme]);

  const handleMount: OnMount = (editor) => {
    innerEditorRef.current = editor;

    // Explicitly associate model language with 'yaml'
    const model = editor.getModel();
    if (model) {
      monaco.editor.setModelLanguage(model, 'yaml');
    }

    // Register Ctrl+S / Cmd+S shortcut inside Monaco
    editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
      onSaveRef.current?.();
    });

    // Register Ctrl+Shift+F / Cmd+Shift+F shortcut for format
    editor.addCommand(
      monaco.KeyMod.CtrlCmd | monaco.KeyMod.Shift | monaco.KeyCode.KeyF,
      () => {
        void formatAction();
      }
    );
  };

  const formatAction = async () => {
    if (!innerEditorRef.current) return;
    const editor = innerEditorRef.current;
    const current = editor.getValue();
    const doc = parseDocument(current);
    if (doc.errors && doc.errors.length > 0) {
      throw new Error(doc.errors[0].message);
    }
    const action = editor.getAction('editor.action.formatDocument');
    if (action && action.isSupported()) {
      try {
        await action.run();
        return;
      } catch {
        // Fallback to YAML parseDocument toString
      }
    }

    const formatted = doc.toString();
    if (formatted !== current) {
      editor.setValue(formatted);
    }
  };

  const findAction = () => {
    const editor = innerEditorRef.current;
    if (!editor) return;
    editor.focus();
    const action = editor.getAction('actions.find');
    if (action) {
      void action.run();
    }
  };

  const focusAction = () => {
    innerEditorRef.current?.focus();
  };

  // Expose methods to parent ref
  useEffect(() => {
    if (editorRef) {
      editorRef.current = {
        formatDocument: formatAction,
        find: findAction,
        focus: focusAction,
      };
    }
  }, [editorRef]);

  return (
    <div className="config-monaco-shell">
      <Editor
        path="config.yaml"
        height="100%"
        language="yaml"
        theme={theme.id}
        value={value}
        onChange={(val) => onChange(val ?? '')}
        onMount={handleMount}
        loading={
          <div className="config-monaco-loading" aria-label={loadingText}>
            <CodeLinesPlaceholder rows={14} />
          </div>
        }
        options={{
          // Monaco measures glyphs on a canvas, so it takes the family as a string rather than
          // through the cascade; this is the operator's monospace role as the document paints it.
          fontFamily: currentFontStack('mono'),
          /* A phone is not a smaller desktop for a source editor. At 13px the code is below the
             16px floor iOS zooms on, `wordWrap: 'off'` forces horizontal scrolling on a surface
             with no keyboard to escape it, and the minimap is decoration standing in a column that
             is already narrow. The measured budget is unchanged on a desktop pointer. */
          fontSize: isNarrowEditor ? 16 : TEXT.body,
          lineHeight: isNarrowEditor ? 24 : 21,
          tabSize: 2,
          insertSpaces: true,
          detectIndentation: false,
          automaticLayout: true,
          scrollBeyondLastLine: false,
          wordWrap: wordWrap ?? (isNarrowEditor ? 'on' : 'off'),
          wrappingIndent: isNarrowEditor ? 'none' : 'same',
          glyphMargin: false,
          lineDecorationsWidth: isNarrowEditor ? 0 : 10,
          minimap: {
            enabled: !isNarrowEditor,
            side: 'right',
            size: 'proportional',
            showSlider: 'always',
            renderCharacters: true,
            scale: 1,
            maxColumn: 100,
          },
          lineNumbers: 'on',
          lineNumbersMinChars: isNarrowEditor ? 2 : 4,
          folding: !isNarrowEditor,
          renderWhitespace: 'selection',
          renderLineHighlight: 'line',
          overviewRulerLanes: isNarrowEditor ? 0 : 2,
          overviewRulerBorder: false,
          hideCursorInOverviewRuler: isNarrowEditor,
          bracketPairColorization: { enabled: true },
          guides: {
            indentation: !isNarrowEditor,
            bracketPairs: !isNarrowEditor,
          },
          scrollbar: {
            vertical: 'visible',
            horizontal: 'visible',
            verticalScrollbarSize: 10,
            horizontalScrollbarSize: 10,
            useShadows: false,
            alwaysConsumeMouseWheel: false,
          },
          fixedOverflowWidgets: true,
        }}
      />
    </div>
  );
};

export default YamlSourceEditor;
