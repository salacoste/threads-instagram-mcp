import { h } from "../vendor/preact.mjs";
import { useEffect, useState } from "../vendor/preact-hooks.mjs";
import htm from "../vendor/htm.mjs";

const html = htm.bind(h);

const STORAGE_KEY = "timcp_studio_theme";
const listeners = new Set();

function normalizeTheme(raw) {
  return raw === "dark" ? "dark" : "light";
}

function readStoredTheme() {
  try {
    if (typeof localStorage !== "undefined") {
      const saved = localStorage.getItem(STORAGE_KEY);
      if (saved === "dark" || saved === "light") {
        return saved;
      }
    }
  } catch {
    // Ignore storage access errors in restricted browser contexts.
  }
  return null;
}

function detectSystemTheme() {
  try {
    if (
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-color-scheme: dark)").matches
    ) {
      return "dark";
    }
  } catch {
    // Ignore matchMedia errors.
  }
  return "light";
}

function applyTheme(theme, persist) {
  const normalized = normalizeTheme(theme);
  if (typeof document !== "undefined" && document.documentElement) {
    document.documentElement.setAttribute("data-theme", normalized);
  }
  if (persist) {
    try {
      if (typeof localStorage !== "undefined") {
        localStorage.setItem(STORAGE_KEY, normalized);
      }
    } catch {
      // Ignore storage write errors.
    }
  }
  listeners.forEach((fn) => {
    try {
      fn(normalized);
    } catch {
      // Ignore subscriber errors.
    }
  });
  return normalized;
}

/**
 * Returns the active Web Studio theme ("light" | "dark"), consulting the DOM
 * attribute first, then localStorage, then prefers-color-scheme.
 */
export function getStudioTheme() {
  if (typeof document !== "undefined" && document.documentElement) {
    const attr = document.documentElement.getAttribute("data-theme");
    if (attr === "dark" || attr === "light") {
      return attr;
    }
  }
  const stored = readStoredTheme();
  if (stored) {
    return stored;
  }
  return detectSystemTheme();
}

/**
 * Initializes the Web Studio theme from localStorage ('timcp_studio_theme')
 * with prefers-color-scheme: dark fallback and applies data-theme on <html>.
 */
export function initStudioTheme() {
  const stored = readStoredTheme();
  const initial = stored || detectSystemTheme();
  return applyTheme(initial, false);
}

/**
 * Toggles between "light" and "dark", persists to localStorage, and updates
 * document.documentElement[data-theme].
 */
export function toggleStudioTheme() {
  const next = getStudioTheme() === "dark" ? "light" : "dark";
  return applyTheme(next, true);
}

/**
 * CSP-safe Preact button component for toggling Web Studio light/dark theme.
 */
export function ThemeToggleButton({ className = "btn" } = {}) {
  const [theme, setTheme] = useState(() => initStudioTheme());

  useEffect(() => {
    listeners.add(setTheme);
    setTheme(getStudioTheme());
    return () => {
      listeners.delete(setTheme);
    };
  }, []);

  const isDark = theme === "dark";
  const label = isDark ? "Light" : "Dark";
  const ariaLabel = isDark ? "Switch to light theme" : "Switch to dark theme";

  return html`
    <button
      type="button"
      class=${className}
      aria-pressed=${isDark ? "true" : "false"}
      aria-label=${ariaLabel}
      title=${ariaLabel}
      onClick=${() => toggleStudioTheme()}
    >
      ${label}
    </button>
  `;
}
