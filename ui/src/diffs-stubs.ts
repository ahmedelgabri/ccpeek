// Stand-ins for what only @pierre/diffs' Shiki backends and bundled theme
// catalogs import. The app always renders with the highlights backend and
// its own registered theme (Diff.tsx), so none of this ever runs — but
// without the stand-ins Vite emits Shiki core, regex engines, grammars,
// themes, and oniguruma wasm into dist, and so into the binary.
// vite.config.ts aliases those imports here.

function shikiUnavailable(): never {
  throw new Error("shiki is not bundled; use the highlights backend");
}

// shiki/langs: no bundled grammars to resolve.
export const bundledLanguages = {};

// shiki/core & shiki/engine/*: unused Shiki runtime backends.
export const createCssVariablesTheme = shikiUnavailable;
export const createHighlighterCore = shikiUnavailable;
export const normalizeTheme = shikiUnavailable;
export const createOnigurumaEngine = shikiUnavailable;
export const createJavaScriptRegexEngine = shikiUnavailable;

// shiki/textmate: unused TextMate tokenizer constants.
export const EncodedTokenMetadata = {};
export const INITIAL = null;

// @pierre/theming/themes and @pierre/highlights/themes/loader: no bundled
// themes, so an unknown name fails with diffs' own "no theme" error.
export const themes = { getTheme: () => undefined };

// shiki/wasm: the oniguruma engine's binary.
export default shikiUnavailable;
