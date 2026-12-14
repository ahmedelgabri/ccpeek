import { useEffect, useState } from "react";

import chartTokens from "./chartTokens.json";

function roleColor(roles: Record<string, string>, key: string) {
  return `var(--color-${Object.hasOwn(roles, key) ? roles[key] : "ink-faint"})`;
}

export const agentColor = (agent: string) =>
  roleColor(chartTokens.agents, agent);
export const toolColor = (kind: string) => roleColor(chartTokens.tools, kind);

export function surfaceMix(token: string, weight: number) {
  return `color-mix(in oklab, var(--color-${token}) ${weight * 100}%, var(--color-surface-2))`;
}

// Theme preference: the system scheme by default, pinnable to light or
// dark. The choice lives in localStorage and lands on the root element
// as data-theme, which flips color-scheme (styles.css) and with it every
// light-dark() token — index.html applies it inline before hydration so
// a pinned theme never flashes.
export type ThemePref = "system" | "light" | "dark";

const KEY = "ccpeek-theme";
let memoryPref: ThemePref = "system";

export function getThemePref(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    return v === "light" || v === "dark" ? v : "system";
  } catch {
    return memoryPref;
  }
}

export function setThemePref(pref: ThemePref) {
  memoryPref = pref;
  if (pref === "system") {
    try {
      localStorage.removeItem(KEY);
    } catch {
      // Storage disabled — in-memory preference still applies for this tab.
    }
    delete document.documentElement.dataset.theme;
  } else {
    try {
      localStorage.setItem(KEY, pref);
    } catch {
      // Storage disabled — in-memory preference still applies for this tab.
    }
    document.documentElement.dataset.theme = pref;
  }
  window.dispatchEvent(new Event("ccpeek-themechange"));
}

// useThemePref is the toggle's state, shared rather than copied: the app
// renders TWO theme toggles (the sidebar rail and the mobile menu), and
// with a useState each, flipping one left the other's glyph and label
// describing the theme from before the click. Both now read the same
// stored preference and re-render on the change event setThemePref
// dispatches — including the one their sibling dispatched.
export function useThemePref(): [ThemePref, (pref: ThemePref) => void] {
  const [pref, setPref] = useState<ThemePref>(getThemePref);
  useEffect(() => {
    const update = () => setPref(getThemePref());
    window.addEventListener("ccpeek-themechange", update);
    return () => window.removeEventListener("ccpeek-themechange", update);
  }, []);
  return [pref, setThemePref];
}

function resolve(pref: ThemePref): "light" | "dark" {
  if (pref !== "system") return pref;
  return window.matchMedia("(prefers-color-scheme: dark)").matches
    ? "dark"
    : "light";
}

// useResolvedTheme reports the scheme in effect and re-renders on both
// toggle changes and system-preference changes — canvas renderers
// (ECharts) resolve their colors at draw time and need the signal.
export function useResolvedTheme(): "light" | "dark" {
  const [theme, setTheme] = useState(() => resolve(getThemePref()));
  useEffect(() => {
    const update = () => setTheme(resolve(getThemePref()));
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    media.addEventListener("change", update);
    window.addEventListener("ccpeek-themechange", update);
    return () => {
      media.removeEventListener("change", update);
      window.removeEventListener("ccpeek-themechange", update);
    };
  }, []);
  return theme;
}

// cssColor resolves a design token (e.g. "--color-accent") to a concrete
// color for canvas consumers. light-dark() values don't resolve through
// getPropertyValue on the root, so a probe element computes the real
// color under the current scheme.
export function cssColor(token: string): string {
  const probe = document.createElement("span");
  probe.style.display = "none";
  probe.style.color = token.startsWith("--") ? `var(${token})` : token;
  document.body.appendChild(probe);
  const color = getComputedStyle(probe).color;
  probe.remove();
  return color;
}
