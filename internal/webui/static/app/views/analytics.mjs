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
  const hgt = 180;
  const pad = 24;
  const vals = series.map((p) => Number(p.followers || 0));
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const span = max - min || 1;
  const pts = series
    .map((p, i) => {
      const x = pad + (i / (series.length - 1)) * (w - pad * 2);
      const y = hgt - pad - ((Number(p.followers || 0) - min) / span) * (hgt - pad * 2);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");

  return html`
    <svg
      class="chart-svg"
      viewBox=${`0 0 ${w} ${hgt}`}
      role="img"
      aria-label="Followers growth trend"
    >
      <polyline
        fill="none"
        stroke="currentColor"
        stroke-width="2.5"
        points=${pts}
      />
      ${series.map((p, i) => {
        const x = pad + (i / (series.length - 1)) * (w - pad * 2);
        const y = hgt - pad - ((Number(p.followers || 0) - min) / span) * (hgt - pad * 2);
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

export function AnalyticsView({ refreshToken }) {
  const [days, setDays] = useState(30);
  const [growth, setGrowth] = useState(null);
  const [bestTime, setBestTime] = useState(null);
  const [loading, setLoading] = useState(true);

  const readonly = Boolean(sessionState.value.readonly);

  async function loadAnalytics() {
    setLoading(true);
    try {
      const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
      const [g, bt] = await Promise.all([
        apiFetch(`/api/v1/analytics/growth?days=${days}`),
        apiFetch(
          `/api/v1/analytics/best-time?timezone=${encodeURIComponent(tz)}`
        ),
      ]);
      setGrowth(g);
      setBestTime(bt);
    } catch (err) {
      pushToast(err.message || "Failed to load analytics", true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadAnalytics();
  }, [days, refreshToken]);

  async function handleSnapshot() {
    if (readonly) return;
    try {
      await apiFetch("/api/v1/analytics/snapshot", { method: "POST", body: {} });
      pushToast("Analytics snapshot queued");
    } catch (err) {
      pushToast(err.message || "Snapshot request failed", true);
    }
  }

  function handleDownloadPDF() {
    window.location.assign("/api/v1/analytics/media-kit?format=pdf");
  }

  const report = growth?.report || {};
  const series = growth?.series || [];
  const grid = bestTime?.heatmap || [];

  return html`
    <section class="stack">
      <div class="card row-between">
        <div class="row">
          <strong>Creator Analytics</strong>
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
            onClick=${handleDownloadPDF}
          >
            Download PDF Media Kit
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
                              <td>${p.caption || ""}</td>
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
                  `}
            </div>
          `}
    </section>
  `;
}
