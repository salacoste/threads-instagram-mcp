import { h } from "../../vendor/preact.mjs";
import { useEffect, useRef, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import Sortable from "../../vendor/sortable.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import { formatDateTime, untrustedText } from "../sanitize.mjs";
import {
  FLOW_TEMPLATES,
  buildCalendarFlowAttachPayload,
} from "../templates/flow_templates.mjs";

const html = htm.bind(h);

function isoDayKey(d) {
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function buildDayColumns(startDate, count = 14) {
  const cols = [];
  const base = new Date(
    Date.UTC(
      startDate.getUTCFullYear(),
      startDate.getUTCMonth(),
      startDate.getUTCDate()
    )
  );
  for (let i = 0; i < count; i++) {
    const d = new Date(base.getTime() + i * 86400000);
    cols.push({
      key: isoDayKey(d),
      weekday: d.getUTCDay(),
      label: d.toLocaleDateString(undefined, {
        weekday: "short",
        month: "short",
        day: "numeric",
        timeZone: "UTC",
      }),
    });
  }
  return cols;
}

function computeRescheduleAt(targetDayKey, existingScheduledAt) {
  let timePart = "14:00:00Z";
  if (existingScheduledAt) {
    const parsed = new Date(existingScheduledAt);
    if (!Number.isNaN(parsed.getTime())) {
      timePart = parsed.toISOString().slice(11, 19) + "Z";
    }
  }
  let candidate = new Date(`${targetDayKey}T${timePart}`);
  const now = new Date();
  const todayKey = isoDayKey(now);
  if (
    targetDayKey === todayKey &&
    !Number.isNaN(candidate.getTime()) &&
    candidate.getTime() <= now.getTime()
  ) {
    candidate = new Date(now.getTime() + 15 * 60 * 1000);
    candidate.setUTCSeconds(0, 0);
  }
  return Number.isNaN(candidate.getTime())
    ? `${targetDayKey}T14:00:00Z`
    : candidate.toISOString().replace(/\.\d{3}Z$/, "Z");
}

export function CalendarView({ refreshToken, onOpenApproval }) {
  const [platform, setPlatform] = useState("");
  const [account, setAccount] = useState("");
  const [debouncedAccount, setDebouncedAccount] = useState("");
  const [data, setData] = useState({
    items: [],
    unscheduled_drafts: [],
    best_times: { slots: [] },
  });
  const [loading, setLoading] = useState(true);
  const [attachItem, setAttachItem] = useState(null);
  const [attachTplID, setAttachTplID] = useState(
    FLOW_TEMPLATES[0]?.id || "lead_magnet"
  );
  const [attaching, setAttaching] = useState(false);
  const gridRef = useRef(null);
  const sortablesRef = useRef([]);

  const sess = sessionState.value;
  const readonly = Boolean(sess.readonly);
  const crmFlowsEnabled = Boolean(sess.features?.crm_flows);
  const columns = buildDayColumns(new Date(), 14);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedAccount(account.trim());
    }, 250);
    return () => clearTimeout(timer);
  }, [account]);

  async function loadCalendar() {
    setLoading(true);
    try {
      const from = columns[0].key + "T00:00:00Z";
      const to = columns[columns.length - 1].key + "T23:59:59Z";
      const params = new URLSearchParams({ from, to });
      if (platform) params.set("platform", platform);
      if (debouncedAccount) params.set("account", debouncedAccount);
      const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
      params.set("timezone", tz);
      const res = await apiFetch(`/api/v1/calendar?${params.toString()}`);
      setData({
        items: Array.isArray(res.items) ? res.items : [],
        unscheduled_drafts: Array.isArray(res.unscheduled_drafts)
          ? res.unscheduled_drafts
          : [],
        best_times: res.best_times || { slots: [] },
      });
    } catch (err) {
      pushToast(err.message || "Failed to load calendar", true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadCalendar();
  }, [platform, debouncedAccount, refreshToken]);

  async function handleAttachFlow(e) {
    e.preventDefault();
    if (!attachItem || readonly) return;
    setAttaching(true);
    try {
      const payload = buildCalendarFlowAttachPayload(attachTplID, {
        accountId: attachItem.account || "",
        pendingOpId: attachItem.id,
      });
      await apiFetch("/api/v1/flows", { method: "POST", body: payload });
      pushToast(
        `Attached DM flow (${payload.name}) to ${attachItem.id} — auto-binds on publish`
      );
      setAttachItem(null);
      await loadCalendar();
    } catch (err) {
      pushToast(err.message || "Failed to attach DM flow", true);
    } finally {
      setAttaching(false);
    }
  }

  async function handleDrop(
    itemId,
    itemKind,
    digest,
    targetDayKey,
    existingScheduledAt
  ) {
    const prev = data;
    if (readonly) {
      setData({
        ...prev,
        items: [...prev.items],
        unscheduled_drafts: [...prev.unscheduled_drafts],
      });
      pushToast("Read-only mode: rescheduling is disabled", true);
      await loadCalendar();
      return;
    }
    if (itemKind === "operation" && targetDayKey === "unscheduled") {
      setData({
        ...prev,
        items: [...prev.items],
        unscheduled_drafts: [...prev.unscheduled_drafts],
      });
      pushToast(
        "Scheduled operations cannot be moved to Unscheduled Drafts",
        true
      );
      await loadCalendar();
      return;
    }
    const scheduleAt =
      targetDayKey === "unscheduled"
        ? ""
        : computeRescheduleAt(targetDayKey, existingScheduledAt);
    try {
      await apiFetch(
        `/api/v1/calendar/items/${encodeURIComponent(itemId)}/reschedule`,
        {
          method: "PATCH",
          body: {
            kind: itemKind,
            schedule_at: scheduleAt,
            expected_digest: digest || "",
          },
        }
      );
      pushToast(
        scheduleAt
          ? `Rescheduled ${itemId} to ${targetDayKey}`
          : `Unscheduled ${itemId}`
      );
      await loadCalendar();
    } catch (err) {
      // Force fresh object/array references so Preact reverts SortableJS DOM mutations.
      setData({
        ...prev,
        items: [...prev.items],
        unscheduled_drafts: [...prev.unscheduled_drafts],
      });
      pushToast(err.message || "Reschedule failed — reverted", true);
      await loadCalendar();
    }
  }

  useEffect(() => {
    for (const s of sortablesRef.current) {
      try {
        s.destroy();
      } catch {
        // ignore
      }
    }
    sortablesRef.current = [];
    if (!gridRef.current || readonly) return;

    const zones = gridRef.current.querySelectorAll("[data-dropzone]");
    zones.forEach((zone) => {
      const instance = Sortable.create(zone, {
        group: "studio-calendar",
        animation: 150,
        ghostClass: "calendar-card-ghost",
        draggable: "[data-draggable='true']",
        onEnd(evt) {
          const toDay = evt.to?.dataset?.dropzone;
          const fromDay = evt.from?.dataset?.dropzone;
          if (!toDay || toDay === fromDay) return;
          const el = evt.item;
          const id = el.dataset.itemId;
          const kind = el.dataset.itemKind;
          const digest = el.dataset.itemDigest || "";
          const existingScheduledAt = el.dataset.itemScheduledAt || "";
          handleDrop(id, kind, digest, toDay, existingScheduledAt);
        },
      });
      sortablesRef.current.push(instance);
    });

    return () => {
      for (const s of sortablesRef.current) {
        try {
          s.destroy();
        } catch {
          // ignore
        }
      }
      sortablesRef.current = [];
    };
  }, [data, readonly]);

  const bestWeekdays = new Set(
    (data.best_times?.slots || []).slice(0, 3).map((s) => s.weekday_num)
  );

  const byDay = {};
  for (const c of columns) byDay[c.key] = [];
  for (const item of data.items) {
    const day = item.scheduled_at ? String(item.scheduled_at).slice(0, 10) : "";
    if (byDay[day]) byDay[day].push(item);
  }

  function renderCard(item) {
    const preview = untrustedText(item.preview);
    const draggable =
      !readonly &&
      (item.kind === "draft" ||
        (item.kind === "operation" && item.phase === "SCHEDULED"));
    const badgeClass =
      item.phase === "PUBLISHED"
        ? "badge-read"
        : item.phase === "FAILED"
        ? "badge-destructive"
        : item.kind === "draft"
        ? "badge-local"
        : "badge-write";

    return html`
      <div
        key=${`${item.kind}:${item.id}`}
        class="calendar-card"
        data-draggable=${draggable ? "true" : "false"}
        data-item-id=${item.id}
        data-item-kind=${item.kind}
        data-item-digest=${item.payload_digest || ""}
        data-item-scheduled-at=${item.scheduled_at || ""}
      >
        <div class="row-between">
          <span class=${`badge ${badgeClass}`}>
            ${item.kind === "draft" ? item.status || "draft" : item.phase}
          </span>
          <span class="muted">${item.platform || ""}</span>
        </div>
        <div class="calendar-card-title">
          ${item.title || preview.text.slice(0, 68) || item.id}
        </div>
        ${preview.untrusted
          ? html`<span class="badge badge-untrusted" data-untrusted="meta"
              >untrusted:${preview.source}</span
            >`
          : null}
        <div class="row-between muted">
          <span>${formatDateTime(item.scheduled_at)}</span>
          ${item.lint_warnings > 0 || item.lint_errors > 0
            ? html`<span class="badge badge-write"
                >${item.lint_errors || 0}E/${item.lint_warnings || 0}W</span
              >`
            : null}
        </div>
        ${item.kind === "operation" && item.phase === "PREPARED" && onOpenApproval
          ? html`
              <button
                type="button"
                class="btn"
                onClick=${() => onOpenApproval(item.id)}
              >
                Review
              </button>
            `
          : null}
        ${crmFlowsEnabled &&
        !readonly &&
        item.kind === "operation" &&
        item.platform === "instagram" &&
        item.phase === "SCHEDULED"
          ? html`
              <button
                type="button"
                class="btn"
                onClick=${() => setAttachItem(item)}
              >
                Attach DM Flow
              </button>
            `
          : null}
      </div>
    `;
  }

  return html`
    <section class="stack">
      <div class="card row-between">
        <div class="row">
          <select
            class="select"
            aria-label="Filter platform"
            value=${platform}
            onChange=${(e) => setPlatform(e.target.value)}
          >
            <option value="">All Platforms</option>
            <option value="threads">Threads</option>
            <option value="instagram">Instagram</option>
          </select>
          <input
            class="input"
            type="text"
            placeholder="Filter account..."
            aria-label="Filter account"
            value=${account}
            onInput=${(e) => setAccount(e.target.value)}
          />
        </div>
        <div class="row">
          <span class="muted">
            ${readonly
              ? "Read-only mode: drag-and-drop disabled"
              : "Drag drafts or SCHEDULED posts across days to reschedule"}
          </span>
          <button type="button" class="btn" onClick=${loadCalendar}>
            Refresh
          </button>
        </div>
      </div>

      ${attachItem
        ? html`
            <form class="card stack" onSubmit=${handleAttachFlow}>
              <div class="row-between">
                <strong>
                  Attach Auto-Bind DM Flow to ${attachItem.id}
                </strong>
                <button
                  type="button"
                  class="btn"
                  onClick=${() => setAttachItem(null)}
                >
                  Close
                </button>
              </div>
              <p class="muted">
                The selected DM flow template will bind to the minted Instagram
                media ID and activate automatically once this scheduled post
                publishes.
              </p>
              <div class="row">
                <select
                  class="select"
                  aria-label="DM Flow Template"
                  value=${attachTplID}
                  onChange=${(e) => setAttachTplID(e.target.value)}
                >
                  ${FLOW_TEMPLATES.map(
                    (tpl) =>
                      html`<option key=${tpl.id} value=${tpl.id}>
                        ${tpl.title}
                      </option>`
                  )}
                </select>
                <button
                  type="submit"
                  class="btn btn-primary"
                  disabled=${attaching}
                >
                  ${attaching ? "Attaching…" : "Attach & Auto-Bind"}
                </button>
              </div>
            </form>
          `
        : null}

      ${loading
        ? html`<div class="card muted">Loading content calendar…</div>`
        : html`
            <div ref=${gridRef} class="calendar-layout">
              <aside class="card stack">
                <div class="row-between">
                  <strong>Unscheduled Drafts</strong>
                  <span class="badge badge-local"
                    >${data.unscheduled_drafts.length}</span
                  >
                </div>
                <div class="calendar-dropzone" data-dropzone="unscheduled">
                  ${data.unscheduled_drafts.length === 0
                    ? html`<div class="muted">No unscheduled drafts.</div>`
                    : data.unscheduled_drafts.map((d) => renderCard(d))}
                </div>
              </aside>

              <div class="calendar-grid">
                ${columns.map((col) => {
                  const isBest = bestWeekdays.has(col.weekday);
                  return html`
                    <div
                      key=${col.key}
                      class=${`calendar-day ${
                        isBest ? "calendar-day-best" : ""
                      }`}
                    >
                      <div class="calendar-day-header">
                        <span>${col.label}</span>
                        ${isBest
                          ? html`<span class="badge badge-read">Peak</span>`
                          : null}
                      </div>
                      <div class="calendar-dropzone" data-dropzone=${col.key}>
                        ${(byDay[col.key] || []).map((item) =>
                          renderCard(item)
                        )}
                      </div>
                    </div>
                  `;
                })}
              </div>
            </div>
          `}
    </section>
  `;
}
