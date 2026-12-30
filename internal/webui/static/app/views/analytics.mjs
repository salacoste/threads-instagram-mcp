import { h } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import { safeHref } from "../sanitize.mjs";

const html = htm.bind(h);

const DAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

function GrowthChart({ series }) {
  if (!Array.isArray(series) || series.length < 2) {
    return html`<div class="muted">
      Capture at least two analytics snapshots to render the follower trend chart.
    </div>`;
  }
  const w = 640;
  const hgt = 190;
  const padLeft = 56;
  const padRight = 20;
  const padTop = 18;
  const padBottom = 28;
  const plotW = w - padLeft - padRight;
  const plotH = hgt - padTop - padBottom;
  const vals = series.map((p) => Number(p.followers || 0));
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const mid = Math.round((min + max) / 2);
  const span = max - min || 1;
  const gridRows = [
    { y: padTop, label: max },
    { y: padTop + plotH / 2, label: mid },
    { y: padTop + plotH, label: min },
  ];
  const pts = series
    .map((p, i) => {
      const x = padLeft + (i / (series.length - 1)) * plotW;
      const y =
        padTop + plotH - ((Number(p.followers || 0) - min) / span) * plotH;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");

  const startDate = series[0]?.date || "";
  const endDate = series[series.length - 1]?.date || "";

  return html`
    <svg
      class="chart-svg"
      viewBox=${`0 0 ${w} ${hgt}`}
      role="img"
      aria-label="Followers growth trend"
    >
      ${gridRows.map(
        (row, idx) => html`
          <g key=${`grid-${idx}`}>
            <line
              x1=${padLeft}
              y1=${row.y}
              x2=${w - padRight}
              y2=${row.y}
              stroke="var(--tk-color-border-default)"
              stroke-width="1"
              stroke-dasharray="3 3"
            />
            <text
              x=${padLeft - 8}
              y=${row.y + 4}
              text-anchor="end"
              font-size="11"
              fill="var(--tk-color-text-secondary)"
            >
              ${row.label}
            </text>
          </g>
        `
      )}
      <text
        x=${padLeft}
        y=${hgt - 6}
        text-anchor="start"
        font-size="11"
        fill="var(--tk-color-text-secondary)"
      >
        ${startDate}
      </text>
      <text
        x=${w - padRight}
        y=${hgt - 6}
        text-anchor="end"
        font-size="11"
        fill="var(--tk-color-text-secondary)"
      >
        ${endDate}
      </text>
      <polyline
        fill="none"
        stroke="currentColor"
        stroke-width="2.5"
        points=${pts}
      />
      ${series.map((p, i) => {
        const x = padLeft + (i / (series.length - 1)) * plotW;
        const y =
          padTop + plotH - ((Number(p.followers || 0) - min) / span) * plotH;
        return html`<circle key=${i} cx=${x} cy=${y} r="3.5" fill="currentColor">
          <title>${`${p.date}: ${p.followers} followers`}</title>
        </circle>`;
      })}
    </svg>
  `;
}

function heatClass(score) {
  if (score >= 0.8) return "heat-4";
  if (score >= 0.55) return "heat-3";
  if (score >= 0.3) return "heat-2";
  if (score > 0) return "heat-1";
  return "heat-0";
}

function accountOptionKey(acct) {
  return `${acct.account_id || ""}|${acct.platform || ""}`;
}

export function AnalyticsView({ refreshToken }) {
  const [days, setDays] = useState(30);
  const [accounts, setAccounts] = useState([]);
  const [selectedAccountKey, setSelectedAccountKey] = useState("");
  const [growth, setGrowth] = useState(null);
  const [bestTime, setBestTime] = useState(null);
  const [loading, setLoading] = useState(true);
  const [downloadingPdf, setDownloadingPdf] = useState(false);

  const sess = sessionState.value;
  const readonly = Boolean(sess.readonly);
  const pdfEnabled = Boolean(sess.features?.pdf);

  async function loadAnalytics() {
    setLoading(true);
    try {
      const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
      const growthParams = new URLSearchParams({ days: String(days) });
      const btParams = new URLSearchParams({ timezone: tz });
      if (selectedAccountKey) {
        const [acctID, plat] = selectedAccountKey.split("|");
        if (acctID) {
          growthParams.set("account", acctID);
          btParams.set("account", acctID);
        }
        if (plat) {
          growthParams.set("platform", plat);
          btParams.set("platform", plat);
        }
      }
      const [g, bt] = await Promise.all([
        apiFetch(`/api/v1/analytics/growth?${growthParams.toString()}`),
        apiFetch(`/api/v1/analytics/best-time?${btParams.toString()}`),
      ]);
      setGrowth(g);
      setBestTime(bt);
      if (Array.isArray(g?.accounts)) {
        if (!selectedAccountKey || g.accounts.length > accounts.length) {
          setAccounts(g.accounts);
        }
      }
    } catch (err) {
      pushToast(err.message || "Failed to load analytics", true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadAnalytics();
  }, [days, selectedAccountKey, refreshToken]);

  async function handleSnapshot() {
    if (readonly) return;
    try {
      const body = {};
      if (selectedAccountKey) {
        const [acctID, plat] = selectedAccountKey.split("|");
        if (acctID) body.account = acctID;
        if (plat) body.platform = plat;
      }
      await apiFetch("/api/v1/analytics/snapshot", { method: "POST", body });
      pushToast("Analytics snapshot queued");
    } catch (err) {
      pushToast(err.message || "Snapshot request failed", true);
    }
  }

  async function handleDownloadPDF() {
    if (!pdfEnabled || downloadingPdf) return;
    setDownloadingPdf(true);
    try {
      const res = await fetch("/api/v1/analytics/media-kit?format=pdf", {
        credentials: "same-origin",
        headers: { Accept: "application/pdf, application/json" },
      });
      if (!res.ok) {
        let msg = `PDF export failed (${res.status})`;
        const text = await res.text().catch(() => "");
        if (text) {
          try {
            const parsed = JSON.parse(text);
            msg = parsed.message || parsed.error || msg;
          } catch {
            // keep default error message
          }
        }
        pushToast(msg, true);
        return;
      }
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "media-kit.pdf";
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (err) {
      pushToast(err.message || "PDF export failed", true);
    } finally {
      setDownloadingPdf(false);
    }
  }

  const report = growth?.report || {};
  const series = growth?.series || [];
  const grid = bestTime?.heatmap || [];
  const activeAccountKey =
    selectedAccountKey ||
    (accounts.length > 0 ? accountOptionKey(accounts[0]) : "");

  return html`
    <section class="stack">
      <div class="card row-between">
        <div class="row">
          <strong>Creator Analytics</strong>
          ${accounts.length > 1
            ? html`
                <select
                  class="select"
                  aria-label="Analytics account"
                  value=${activeAccountKey}
                  onChange=${(e) => setSelectedAccountKey(e.target.value)}
                >
                  ${accounts.map((a) => {
                    const key = accountOptionKey(a);
                    const label = a.handle
                      ? `@${a.handle} (${a.platform})`
                      : `${a.account_id} (${a.platform})`;
                    return html`<option key=${key} value=${key}>
                      ${label}
                    </option>`;
                  })}
                </select>
              `
            : null}
          <select
            class="select"
            aria-label="Analytics window"
            value=${days}
            onChange=${(e) => setDays(Number(e.target.value))}
          >
            <option value="7">Last 7 days</option>
            <option value="30">Last 30 days</option>
            <option value="90">Last 90 days</option>
          </select>
        </div>
        <div class="row">
          <button
            type="button"
            class="btn"
            disabled=${readonly}
            onClick=${handleSnapshot}
          >
            Capture Snapshot
          </button>
          <button
            type="button"
            class="btn btn-primary"
            disabled=${!pdfEnabled || downloadingPdf}
            title=${pdfEnabled
              ? "Download PDF Media Kit"
              : "PDF media kit renderer is not enabled"}
            onClick=${handleDownloadPDF}
          >
            ${downloadingPdf ? "Generating PDF…" : "Download PDF Media Kit"}
          </button>
        </div>
      </div>

      ${loading
        ? html`<div class="card muted">Loading analytics…</div>`
        : html`
            <div class="kpi-grid">
              <div class="card">
                <div class="kpi-label">Followers</div>
                <div class="kpi-value">${report.followers_end || 0}</div>
                <div class="muted">
                  Delta: ${report.followers_delta >= 0 ? "+" : ""}${report.followers_delta || 0}
                </div>
              </div>
              <div class="card">
                <div class="kpi-label">Views / Reach</div>
                <div class="kpi-value">${report.views_or_reach_current || 0}</div>
                <div class="muted">Coverage: ${report.snapshot_coverage || "none"}</div>
              </div>
              <div class="card">
                <div class="kpi-label">Interactions</div>
                <div class="kpi-value">${report.interactions_current || 0}</div>
                <div class="muted">
                  Cadence: ${(report.posting_cadence_per_week || 0).toFixed(1)}/wk
                </div>
              </div>
              <div class="card">
                <div class="kpi-label">Engagement Rate</div>
                <div class="kpi-value">
                  ${((report.overall_engagement_rate || 0) * 100).toFixed(2)}%
                </div>
                <div class="muted">${report.platform || "all"}</div>
              </div>
            </div>

            <div class="card stack">
              <strong>Follower Growth Trend</strong>
              <${GrowthChart} series=${series} />
            </div>

            <div class="card stack">
              <div class="row-between">
                <strong>Best-Time-to-Post Heatmap (7×24)</strong>
                <span class="muted">
                  Timezone: ${bestTime?.report?.timezone || "UTC"} (${bestTime?.report?.total_posts_analyzed || 0} posts)
                </span>
              </div>
              <div class="table-wrap">
                <div class="heatmap-grid" aria-label="Best time heatmap">
                  <span></span>
                  ${Array.from({ length: 24 }, (_, hr) =>
                    html`<span key=${hr} class="muted">${hr % 6 === 0 ? hr : ""}</span>`
                  )}
                  ${DAYS.map((dayName, dIdx) => {
                    const row = Array.isArray(grid[dIdx]) ? grid[dIdx] : [];
                    return html`
                      <span key=${`lbl-${dIdx}`} class="muted">${dayName}</span>
                      ${Array.from({ length: 24 }, (_, hr) => {
                        const val = Number(row[hr] || 0);
                        return html`<div
                          key=${`c-${dIdx}-${hr}`}
                          class=${`heatmap-cell ${heatClass(val)}`}
                          title=${`${dayName} ${String(hr).padStart(2, "0")}:00 — score ${(val * 100).toFixed(0)}%`}
                        ></div>`;
                      })}
                    `;
                  })}
                </div>
              </div>
            </div>

            <div class="card stack">
              <div class="row-between">
                <strong>Top Performing Posts</strong>
                <span class="badge badge-untrusted" data-untrusted="meta"
                  >untrusted:meta</span
                >
              </div>
              ${(report.top_posts || []).length === 0
                ? html`<div class="muted">No ranked posts in this period yet.</div>`
                : html`
                    <div class="table-wrap">
                      <table class="data-table">
                        <thead>
                          <tr>
                            <th>Format</th>
                            <th>Views/Reach</th>
                            <th>Interactions</th>
                            <th>Eng. Rate</th>
                            <th>Caption</th>
                            <th>Link</th>
                          </tr>
                        </thead>
                        <tbody>
                          ${(report.top_posts || []).map((p) => {
                            const href = safeHref(p.permalink);
                            return html`
                              <tr key=${p.id}>
                                <td><span class="badge badge-local">${p.format}</span></td>
                                <td>${p.views_or_reach}</td>
                                <td>${p.interactions}</td>
                                <td>${((p.engagement_rate || 0) * 100).toFixed(2)}%</td>
                                <td data-untrusted="meta">${p.caption || ""}</td>
                                <td>
                                  ${href
                                    ? html`<a
                                        href=${href}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                        >Open</a
                                      >`
                                    : html`<span class="muted">—</span>`}
                                </td>
                              </tr>
                            `;
                          })}
                        </tbody>
                      </table>
                    </div>
                  `}
            </div>
          `}
    </section>
  `;
}
