import { h, render } from "../vendor/preact.mjs";
import { useEffect, useState } from "../vendor/preact-hooks.mjs";
import htm from "../vendor/htm.mjs";
import {
  exchangeBootstrapCode,
  loadSession,
  logoutSession,
  pushToast,
  sessionState,
  toasts,
} from "./api.mjs";
import { connectSSE, disconnectSSE, onStudioEvent, sseStatus } from "./sse.mjs";
import { CalendarView } from "./views/calendar.mjs";
import { ApprovalsView } from "./views/approvals.mjs";
import { DraftsView } from "./views/drafts.mjs";
import { AnalyticsView } from "./views/analytics.mjs";
import { FlowsView } from "./views/flows.mjs";
import { LeadsView } from "./views/leads.mjs";
import { ClientReviewView } from "./views/review.mjs";

const html = htm.bind(h);

const BASE_TABS = [
  { id: "calendar", label: "Calendar" },
  { id: "approvals", label: "Approvals" },
  { id: "drafts", label: "Drafts" },
  { id: "analytics", label: "Analytics" },
];

const CRM_TABS = [
  { id: "flows", label: "Flows" },
  { id: "leads", label: "Leads" },
];

function useSignalValue(sig) {
  const [val, setVal] = useState(sig.value);
  useEffect(() => sig.subscribe((v) => setVal(v)), [sig]);
  return val;
}

function LoginPanel() {
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);

  async function onSubmit(e) {
    e.preventDefault();
    if (!code.trim()) return;
    setBusy(true);
    try {
      await exchangeBootstrapCode(code);
      pushToast("Signed in to Web Studio");
    } catch (err) {
      pushToast(err.message || "Bootstrap exchange failed", true);
    } finally {
      setBusy(false);
    }
  }

  return html`
    <main class="studio-main">
      <form class="card stack login-card" onSubmit=${onSubmit}>
        <div class="row">
          <span class="studio-logo-dot">TI</span>
          <h1 class="studio-title">Web Studio Sign-In</h1>
        </div>
        <p class="muted">
          Run <code class="mono">threads-instagram-mcp studio open</code> to mint a
          single-use 60-second loopback bootstrap code, then paste it below.
        </p>
        <div class="field">
          <label for="bootstrap-code">One-Time Bootstrap Code</label>
          <input
            id="bootstrap-code"
            class="input mono"
            type="password"
            autocomplete="one-time-code"
            placeholder="Paste 60s bootstrap code"
            value=${code}
            onInput=${(e) => setCode(e.target.value)}
          />
        </div>
        <button type="submit" class="btn btn-primary" disabled=${busy}>
          ${busy ? "Signing in…" : "Sign In"}
        </button>
      </form>
    </main>
  `;
}

function StudioApp() {
  const sess = useSignalValue(sessionState);
  const sse = useSignalValue(sseStatus);
  const toastList = useSignalValue(toasts);

  const [tab, setTab] = useState("calendar");
  const [theme, setTheme] = useState(() => {
    try {
      return localStorage.getItem("tim_studio_theme") || "light";
    } catch {
      return "light";
    }
  });
  const [refreshToken, setRefreshToken] = useState(0);
  const [focusOpID, setFocusOpID] = useState("");

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      localStorage.setItem("tim_studio_theme", theme);
    } catch {
      // ignore storage errors
    }
  }, [theme]);

  useEffect(() => {
    loadSession();
  }, []);

  useEffect(() => {
    if (!sess.authenticated) {
      disconnectSSE();
      return;
    }
    connectSSE();
    const unsub = onStudioEvent(() => {
      setRefreshToken((n) => n + 1);
    });
    return () => {
      unsub();
      disconnectSSE();
    };
  }, [sess.authenticated]);

  function openApproval(opID) {
    setFocusOpID(opID);
    setTab("approvals");
  }

  const crmFlowsEnabled = Boolean(sess.features?.crm_flows);
  const visibleTabs = crmFlowsEnabled ? [...BASE_TABS, ...CRM_TABS] : BASE_TABS;

  return html`
    <div class="studio-shell">
      <header class="studio-header">
        <div class="studio-brand">
          <span class="studio-logo-dot">TI</span>
          <h1 class="studio-title">Web Studio</h1>
        </div>

        ${sess.authenticated
          ? html`
              <nav class="studio-tabs" role="tablist" aria-label="Studio sections">
                ${visibleTabs.map(
                  (t) => html`
                    <button
                      key=${t.id}
                      type="button"
                      role="tab"
                      class="studio-tab"
                      aria-selected=${tab === t.id ? "true" : "false"}
                      onClick=${() => setTab(t.id)}
                    >
                      ${t.label}
                    </button>
                  `
                )}
              </nav>
            `
          : null}

        <div class="studio-header-meta">
          ${sess.authenticated
            ? html`
                <span class="badge badge-local">
                  <span class=${`sse-dot sse-${sse}`}></span>
                  ${sse}
                </span>
                ${sess.readonly
                  ? html`<span class="badge badge-read">READ-ONLY</span>`
                  : null}
                ${sess.dry_run
                  ? html`<span class="badge badge-write">DRY-RUN</span>`
                  : null}
                <span class="mono muted">${sess.principal_id}</span>
              `
            : null}
          <button
            type="button"
            class="btn"
            onClick=${() => setTheme(theme === "dark" ? "light" : "dark")}
          >
            ${theme === "dark" ? "Light" : "Dark"}
          </button>
          ${sess.authenticated
            ? html`
                <button type="button" class="btn" onClick=${logoutSession}>
                  Sign Out
                </button>
              `
            : null}
        </div>
      </header>

      ${!sess.loaded
        ? html`<main class="studio-main"><div class="card muted">Initializing Web Studio…</div></main>`
        : !sess.authenticated
        ? html`<${LoginPanel} />`
        : html`
            <main class="studio-main">
              ${sess.readonly
                ? html`<div class="studio-banner">
                    Server is running in --readonly mode. All mutating actions are
                    disabled.
                  </div>`
                : null}
              ${sess.dry_run
                ? html`<div class="studio-banner">
                    Server is running in --dry-run mode. Operations execute as
                    pre-flight validations only.
                  </div>`
                : null}

              ${tab === "calendar"
                ? html`<${CalendarView}
                    refreshToken=${refreshToken}
                    onOpenApproval=${openApproval}
                  />`
                : null}
              ${tab === "approvals"
                ? html`<${ApprovalsView}
                    refreshToken=${refreshToken}
                    focusOpID=${focusOpID}
                    onClearFocus=${() => setFocusOpID("")}
                  />`
                : null}
              ${tab === "drafts"
                ? html`<${DraftsView}
                    refreshToken=${refreshToken}
                    onPromoted=${openApproval}
                  />`
                : null}
              ${tab === "analytics"
                ? html`<${AnalyticsView} refreshToken=${refreshToken} />`
                : null}
              ${crmFlowsEnabled && tab === "flows"
                ? html`<${FlowsView} refreshToken=${refreshToken} />`
                : null}
              ${crmFlowsEnabled && tab === "leads"
                ? html`<${LeadsView} refreshToken=${refreshToken} />`
                : null}
            </main>
          `}

      <div class="toast-stack" aria-live="polite">
        ${toastList.map(
          (t) => html`<div
            key=${t.id}
            class=${`toast ${t.isError ? "toast-error" : ""}`}
          >
            ${t.message}
          </div>`
        )}
      </div>
    </div>
  `;
}

const mountEl = document.getElementById("studio-root");
if (mountEl) {
  const isClientReviewRoute =
    typeof window !== "undefined" &&
    window.location.pathname.startsWith("/studio/review/");
  render(
    isClientReviewRoute ? html`<${ClientReviewView} />` : html`<${StudioApp} />`,
    mountEl
  );
}
