import { h, render } from "../vendor/preact.mjs";
import { useEffect, useState } from "../vendor/preact-hooks.mjs";
import htm from "../vendor/htm.mjs";
import {
  enterDemoSession,
  exchangeBootstrapCode,
  loadSession,
  logoutSession,
  pushToast,
  sessionState,
  toasts,
} from "./api.mjs";
import { connectSSE, disconnectSSE, onStudioEvent, sseStatus } from "./sse.mjs";
import { initStudioTheme, ThemeToggleButton } from "./theme.mjs";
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

function LoginPanel({ demoAvailable }) {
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

  async function onEnterDemo() {
    setBusy(true);
    try {
      await enterDemoSession();
      pushToast("Entered Web Studio Demo Mode");
    } catch (err) {
      pushToast(err.message || "Demo sign-in failed", true);
    } finally {
      setBusy(false);
    }
  }

  return html`
    <main class="studio-main">
      <form class="card stack login-card" onSubmit=${onSubmit}>
        <div class="row">
          <span class="studio-logo-dot">TI</span>
          <h1 class="studio-title">
            ${demoAvailable ? "Web Studio Demo" : "Web Studio Sign-In"}
          </h1>
        </div>
        ${demoAvailable
          ? html`
              <p class="muted">
                Local synthetic sandbox active — zero credentials or Meta API
                calls required.
              </p>
              <button
                type="button"
                class="btn btn-primary"
                disabled=${busy}
                onClick=${onEnterDemo}
              >
                ${busy ? "Opening Demo…" : "Enter Demo Studio"}
              </button>
            `
          : html`
              <p class="muted">
                Run <code class="mono">threads-instagram-mcp studio open</code>
                to mint a single-use 60-second loopback bootstrap code, then
                paste it below.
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
            `}
      </form>
    </main>
  `;
}

function StudioApp() {
  const sess = useSignalValue(sessionState);
  const sse = useSignalValue(sseStatus);
  const toastList = useSignalValue(toasts);

  const [tab, setTab] = useState("calendar");
  const [refreshToken, setRefreshToken] = useState(0);
  const [focusOpID, setFocusOpID] = useState("");
  const [focusScheduleAt, setFocusScheduleAt] = useState("");

  useEffect(() => {
    loadSession({ autoDemo: true });
  }, []);

  useEffect(() => {
    if (!sess.authenticated) {
      disconnectSSE();
      return;
    }
    connectSSE();
    const unsub = onStudioEvent((ev) => {
      if (ev?.type === "heartbeat") return;
      setRefreshToken((n) => n + 1);
    });
    return () => {
      unsub();
      disconnectSSE();
    };
  }, [sess.authenticated]);

  function openApproval(opID, scheduleAt = "") {
    setFocusOpID(opID);
    setFocusScheduleAt(scheduleAt || "");
    setTab("approvals");
  }

  const crmFlowsEnabled = Boolean(sess.features?.crm_flows);
  const demoMode = Boolean(sess.features?.demo_mode);
  const visibleTabs = crmFlowsEnabled ? [...BASE_TABS, ...CRM_TABS] : BASE_TABS;

  useEffect(() => {
    if (!crmFlowsEnabled && (tab === "flows" || tab === "leads")) {
      setTab("calendar");
    }
  }, [crmFlowsEnabled, tab]);

  return html`
    <div class="studio-shell">
      ${demoMode
        ? html`<div class="studio-demo-banner" role="status">
            DEMO MODE — Local synthetic fixtures · Zero Meta API calls
          </div>`
        : null}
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
                <span class="mono muted studio-principal" title=${sess.principal_id}>${sess.principal_id}</span>
              `
            : null}
          <${ThemeToggleButton} />
          ${sess.authenticated
            ? html`
                <button
                  type="button"
                  class="btn"
                  onClick=${() => {
                    disconnectSSE();
                    logoutSession();
                  }}
                >
                  Sign Out
                </button>
              `
            : null}
        </div>
      </header>

      ${!sess.loaded
        ? html`<main class="studio-main"><div class="card muted">Initializing Web Studio…</div></main>`
        : !sess.authenticated
        ? html`<${LoginPanel} demoAvailable=${sess.demo_mode_available} />`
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
                    focusScheduleAt=${focusScheduleAt}
                    onClearFocus=${() => {
                      setFocusOpID("");
                      setFocusScheduleAt("");
                    }}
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

initStudioTheme();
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
