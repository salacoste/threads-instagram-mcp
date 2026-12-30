import { signal } from "../vendor/signals.mjs";

export const sessionState = signal({
  loaded: false,
  authenticated: false,
  demo_mode_available: false,
  principal_id: "",
  mode: "",
  auth_kind: "",
  readonly: false,
  dry_run: false,
  features: {},
  csrf_token: "",
});

export const toasts = signal([]);

let toastSeq = 0;

export function pushToast(message, isError = false) {
  const id = ++toastSeq;
  toasts.value = [...toasts.value, { id, message: String(message), isError }];
  setTimeout(() => {
    toasts.value = toasts.value.filter((t) => t.id !== id);
  }, 4500);
}

async function fetchAuthMode() {
  try {
    const res = await fetch("/studio/auth/mode", {
      credentials: "same-origin",
      headers: { Accept: "application/json" },
    });
    if (!res.ok) return { demo_mode: false };
    return await res.json();
  } catch {
    return { demo_mode: false };
  }
}

export async function enterDemoSession() {
  const res = await fetch("/studio/auth/demo", {
    method: "POST",
    credentials: "same-origin",
    headers: { Accept: "application/json" },
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(body.message || body.error || `Demo sign-in failed (${res.status})`);
  }
  return loadSession();
}

export async function loadSession(opts = {}) {
  try {
    const res = await fetch("/api/v1/session", {
      credentials: "same-origin",
      headers: { Accept: "application/json" },
    });
    if (res.status === 401) {
      const modeInfo = await fetchAuthMode();
      const demoAvailable = Boolean(modeInfo && modeInfo.demo_mode);
      if (demoAvailable && opts.autoDemo) {
        return enterDemoSession();
      }
      sessionState.value = {
        ...sessionState.value,
        loaded: true,
        authenticated: false,
        demo_mode_available: demoAvailable,
        csrf_token: "",
      };
      return null;
    }
    if (!res.ok) {
      throw new Error(`Session check failed (${res.status})`);
    }
    const data = await res.json();
    sessionState.value = {
      loaded: true,
      authenticated: true,
      demo_mode_available: Boolean(data.features && data.features.demo_mode),
      principal_id: data.principal_id || "",
      mode: data.mode || "",
      auth_kind: data.auth_kind || "",
      readonly: Boolean(data.readonly),
      dry_run: Boolean(data.dry_run),
      features: data.features || {},
      csrf_token: data.csrf_token || "",
    };
    return sessionState.value;
  } catch (err) {
    sessionState.value = {
      ...sessionState.value,
      loaded: true,
      authenticated: false,
    };
    pushToast(err.message || "Failed to load session", true);
    return null;
  }
}

export async function exchangeBootstrapCode(code) {
  const res = await fetch("/studio/auth/exchange", {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json",
    },
    body: JSON.stringify({ code: code.trim() }),
  });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(body.message || body.error || `Login failed (${res.status})`);
  }
  return loadSession();
}

export async function logoutSession() {
  const wasRemote = sessionState.value.mode === "remote";
  await apiFetch("/studio/auth/logout", { method: "POST" }).catch(() => {});
  const modeInfo = wasRemote ? { demo_mode: false } : await fetchAuthMode();
  sessionState.value = {
    ...sessionState.value,
    authenticated: false,
    demo_mode_available: Boolean(modeInfo && modeInfo.demo_mode),
    principal_id: "",
    readonly: false,
    dry_run: false,
    features: {},
    csrf_token: "",
  };
  if (wasRemote && typeof window !== "undefined") {
    window.location.assign("/studio");
  }
}

/**
 * CSRF-aware same-origin JSON API fetch wrapper.
 */
export async function apiFetch(path, opts = {}) {
  const method = (opts.method || "GET").toUpperCase();
  const headers = {
    Accept: "application/json",
    ...(opts.headers || {}),
  };
  if (opts.body !== undefined && !headers["Content-Type"]) {
    headers["Content-Type"] = "application/json";
  }
  if (["POST", "PUT", "PATCH", "DELETE"].includes(method)) {
    const csrf = sessionState.value.csrf_token;
    if (csrf) {
      headers["X-CSRF-Token"] = csrf;
    }
  }
  const res = await fetch(path, {
    ...opts,
    method,
    credentials: "same-origin",
    headers,
    body:
      opts.body !== undefined && typeof opts.body !== "string"
        ? JSON.stringify(opts.body)
        : opts.body,
  });

  if (res.status === 401) {
    sessionState.value = {
      ...sessionState.value,
      authenticated: false,
      csrf_token: "",
    };
  }

  const text = await res.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { raw: text };
    }
  }
  if (!res.ok) {
    const msg =
      (data && (data.message || data.error)) || `Request failed (${res.status})`;
    const err = new Error(msg);
    err.status = res.status;
    err.payload = data;
    throw err;
  }
  return data;
}
