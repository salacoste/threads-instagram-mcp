import { h } from "../../vendor/preact.mjs";
import { useEffect, useState } from "../../vendor/preact-hooks.mjs";
import htm from "../../vendor/htm.mjs";
import { apiFetch, pushToast, sessionState } from "../api.mjs";
import { formatDateTime, untrustedText } from "../sanitize.mjs";
import { FLOW_TEMPLATES } from "../templates/flow_templates.mjs";

const html = htm.bind(h);

const NODE_TYPES = [
  { type: "send", label: "Send DM" },
  { type: "quick_reply_wait", label: "Quick Reply" },
  { type: "capture_email", label: "Capture Email" },
  { type: "tag", label: "Tag Contact" },
  { type: "delay_in_window", label: "Delay (<=23h)" },
  { type: "webhook_emit", label: "Webhook Emit" },
  { type: "handoff_human", label: "Handoff Human" },
];

function defaultNode(type, idx) {
  const id = `n${idx}`;
  switch (type) {
    case "send":
      return { id, type, text: "Thanks for commenting! Reply here to unlock the guide.", next_node_id: "" };
    case "quick_reply_wait":
      return {
        id,
        type,
        text: "Ready for the link?",
        max_retries: 2,
        buttons: [{ title: "Yes, send it!", payload: "tim_qr:yes", next_node_id: "" }],
        fallback_node_id: "",
      };
    case "capture_email":
      return {
        id,
        type,
        prompt: "Reply with your best email address.",
        consent_notice: "By replying with your email, you consent to receive this resource and updates. Reply STOP to opt out anytime.",
        save_var: "lead_email",
        max_retries: 2,
        next_node_id: "",
        fallback_node_id: "",
      };
    case "tag":
      return { id, type, action: "add", tags: ["guide-lead"], next_node_id: "" };
    case "delay_in_window":
      return { id, type, delay_seconds: 900, next_node_id: "" };
    case "webhook_emit":
      return { id, type, url: "https://hooks.example.com/crm", preset: "generic", secret_vault_key: "", next_node_id: "" };
    case "handoff_human":
      return { id, type, reason: "needs_human_followup", message: "Your conversation has been routed to our team." };
    default:
      return { id, type: "send", text: "", next_node_id: "" };
  }
}

function formatDelayLabel(secs) {
  const n = Number(secs) || 0;
  if (n <= 0) return "0s";
  const hrs = Math.floor(n / 3600);
  const mins = Math.floor((n % 3600) / 60);
  const rem = n % 60;
  const parts = [];
  if (hrs > 0) parts.push(`${hrs}h`);
  if (mins > 0) parts.push(`${mins}m`);
  if (rem > 0 || parts.length === 0) parts.push(`${rem}s`);
  return parts.join(" ");
}

function nodeSummary(n) {
  if (!n) return "Configure node";
  switch (n.type) {
    case "send":
      return n.text || "Configure message";
    case "quick_reply_wait":
      return n.text || n.prompt || "Configure quick replies";
    case "capture_email":
      return n.prompt || "Configure email prompt";
    case "tag": {
      const list = Array.isArray(n.tags) && n.tags.length > 0 ? n.tags : n.tag ? [n.tag] : [];
      return list.length > 0 ? `${n.action || "add"}: ${list.join(", ")}` : "Configure tags";
    }
    case "delay_in_window": {
      const secs = Number(n.delay_seconds) || (Number(n.delay_minutes) ? Number(n.delay_minutes) * 60 : 0);
      return secs > 0 ? `${formatDelayLabel(secs)} (${secs}s) delay` : "Configure delay";
    }
    case "webhook_emit":
      return n.url || "Configure webhook URL";
    case "handoff_human":
      return n.message || n.reason || n.note || "Handoff to human inbox";
    default:
      return n.text || n.prompt || n.url || "Configure node";
  }
}

const EMPTY_FLOW = {
  id: "",
  account_id: "",
  name: "",
  trigger_kind: "comment_keyword",
  trigger_config: { keywords: ["GUIDE"] },
  keywords: "GUIDE",
  hourly_cap: 200,
  enabled: false,
  current_version: 0,
  entry_node_id: "n1",
  pending_op_id: "",
  nodes: [defaultNode("send", 1)],
};

function computeEdges(nodes) {
  const idxMap = new Map();
  nodes.forEach((n, i) => idxMap.set(n.id, i));
  const edges = [];
  nodes.forEach((n, fromIdx) => {
    const push = (toID, label) => {
      if (toID && idxMap.has(toID)) {
        edges.push({ fromIdx, toIdx: idxMap.get(toID), label });
      }
    };
    push(n.next_node_id, "");
    if (Array.isArray(n.branches)) {
      n.branches.forEach((b) => push(b.next_node_id, b.title || b.payload || ""));
    }
    if (Array.isArray(n.buttons)) {
      n.buttons.forEach((b) => push(b.next_node_id, b.title || b.payload || ""));
    }
    push(n.fallback_node_id, "fallback");
  });
  return edges;
}

function formatWindowCountdown(expiresAt, nowMs) {
  if (!expiresAt) return { label: "Awaiting first reply", expired: false };
  const diff = Date.parse(expiresAt) - nowMs;
  if (Number.isNaN(diff)) return { label: String(expiresAt), expired: false };
  if (diff <= 0) return { label: "24h Window Expired", expired: true };
  const mins = Math.floor(diff / 60000);
  const hrs = Math.floor(mins / 60);
  const rem = mins % 60;
  return { label: `${hrs}h ${rem}m left`, expired: false };
}

export function FlowsView({ refreshToken }) {
  const [flows, setFlows] = useState([]);
  const [loading, setLoading] = useState(true);
  const [form, setForm] = useState(EMPTY_FLOW);
  const [selectedNodeID, setSelectedNodeID] = useState("n1");
  const [validation, setValidation] = useState(null);
  const [drawer, setDrawer] = useState(""); // "" | "simulate" | "sessions"
  const [simEvents, setSimEvents] = useState([
    { kind: "comment", text: "GUIDE", payload: "" },
    { kind: "quick_reply", text: "", payload: "tim_qr:followed" },
    { kind: "dm", text: "creator@example.com", payload: "" },
  ]);
  const [simResult, setSimResult] = useState(null);
  const [sessions, setSessions] = useState([]);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [toggleModal, setToggleModal] = useState(false);
  const [deleteModal, setDeleteModal] = useState(false);
  const [deletePhrase, setDeletePhrase] = useState("");
  const [tagDraftByNode, setTagDraftByNode] = useState({});

  const readonly = Boolean(sessionState.value.readonly);

  async function loadFlows() {
    setLoading(true);
    try {
      const res = await apiFetch("/api/v1/flows");
      setFlows(Array.isArray(res.flows) ? res.flows : []);
    } catch (err) {
      pushToast(err.message || "Failed to load DM flows", true);
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadFlows();
  }, [refreshToken]);

  useEffect(() => {
    if (drawer !== "sessions") return;
    const t = setInterval(() => setNowMs(Date.now()), 30000);
    return () => clearInterval(t);
  }, [drawer]);

  useEffect(() => {
    if (!drawer && !toggleModal && !deleteModal) return;
    const onKeyDown = (e) => {
      if (e.key !== "Escape") return;
      if (deleteModal) {
        setDeleteModal(false);
      } else if (toggleModal) {
        setToggleModal(false);
      } else if (drawer) {
        setDrawer("");
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [drawer, toggleModal, deleteModal]);

  function selectFlow(fl) {
    const dag = fl.dag && typeof fl.dag === "object" ? fl.dag : { nodes: [] };
    const nodes = Array.isArray(dag.nodes) && dag.nodes.length > 0 ? dag.nodes : [defaultNode("send", 1)];
    const trig = fl.trigger_config && typeof fl.trigger_config === "object" ? { ...fl.trigger_config } : {};
    setForm({
      id: fl.id,
      account_id: fl.account_id || "",
      name: fl.name || "",
      trigger_kind: fl.trigger_kind || "comment_keyword",
      trigger_config: trig,
      keywords: Array.isArray(trig.keywords) ? trig.keywords.join(", ") : "",
      hourly_cap: fl.hourly_cap || 200,
      enabled: Boolean(fl.enabled),
      current_version: fl.current_version || 1,
      entry_node_id: fl.entry_node_id || nodes[0].id,
      pending_op_id: fl.pending_op_id || "",
      nodes,
    });
    setSelectedNodeID(nodes[0].id);
    setTagDraftByNode({});
    setValidation(null);
    setSimResult(null);
  }

  function applyTemplate(tpl) {
    if (!tpl) return;
    const nodes = JSON.parse(JSON.stringify(tpl.dag?.nodes || []));
    const trig = tpl.trigger_config ? JSON.parse(JSON.stringify(tpl.trigger_config)) : {};
    const kw = Array.isArray(trig.keywords) ? trig.keywords.join(", ") : "";
    setForm({
      id: "",
      account_id: form.account_id || "",
      name: tpl.title || "Flow Template",
      trigger_kind: tpl.trigger_kind || "comment_keyword",
      trigger_config: trig,
      keywords: kw,
      hourly_cap: tpl.hourly_cap || 200,
      enabled: false,
      current_version: 0,
      entry_node_id: tpl.entry_node_id || nodes[0]?.id || "n_entry",
      pending_op_id: "",
      nodes: nodes.length > 0 ? nodes : [defaultNode("send", 1)],
    });
    setSelectedNodeID(tpl.entry_node_id || nodes[0]?.id || "n_entry");
    setTagDraftByNode({});
    setValidation(null);
    setSimResult(null);
    pushToast(`Loaded template: ${tpl.title}`);
  }

  function buildPayload() {
    const keywords = form.keywords.split(",").map((s) => s.trim()).filter(Boolean);
    const trigger_config = { ...(form.trigger_config || {}), keywords };
    const payload = {
      account_id: form.account_id.trim(),
      name: form.name.trim(),
      trigger_kind: form.trigger_kind,
      trigger_config,
      hourly_cap: Number(form.hourly_cap) || 200,
      entry_node_id: form.entry_node_id || (form.nodes[0]?.id || ""),
      dag: { nodes: form.nodes },
    };
    if (form.pending_op_id) {
      payload.pending_op_id = form.pending_op_id;
    }
    return payload;
  }

  async function handleSave(e) {
    e.preventDefault();
    if (readonly) return;
    try {
      const body = buildPayload();
      const saved = form.id
        ? await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}`, { method: "PUT", body })
        : await apiFetch("/api/v1/flows", { method: "POST", body });
      selectFlow(saved);
      pushToast(form.id ? `Updated flow (v${saved.current_version})` : "Flow created (disabled by default)");
      await loadFlows();
    } catch (err) {
      pushToast(err.message || "Failed to save flow", true);
    }
  }

  async function handleValidate() {
    if (!form.id) {
      pushToast("Save the flow first to validate it", true);
      return;
    }
    try {
      const res = await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}/validate`, {
        method: "POST",
        body: { dag: { nodes: form.nodes } },
      });
      setValidation(res);
    } catch (err) {
      pushToast(err.message || "Validation failed", true);
    }
  }

  async function handleSimulate() {
    if (!form.id) {
      pushToast("Save the flow first to simulate", true);
      return;
    }
    try {
      const res = await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}/simulate`, {
        method: "POST",
        body: { dag: { nodes: form.nodes }, events: simEvents },
      });
      setSimResult(res);
    } catch (err) {
      pushToast(err.message || "Simulation failed", true);
    }
  }

  async function openSessions() {
    if (!form.id) return;
    setDrawer("sessions");
    try {
      const res = await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}/sessions`);
      setSessions(Array.isArray(res.sessions) ? res.sessions : []);
      setNowMs(Date.now());
    } catch (err) {
      pushToast(err.message || "Failed to load sessions", true);
    }
  }

  async function confirmToggle() {
    if (readonly || !form.id) return;
    try {
      const nextEnabled = !form.enabled;
      const updated = await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}/toggle`, {
        method: "POST",
        body: { enabled: nextEnabled, confirm: true },
      });
      setForm({ ...form, enabled: Boolean(updated.enabled) });
      setToggleModal(false);
      pushToast(updated.enabled ? "Flow enabled" : "Flow disabled");
      await loadFlows();
    } catch (err) {
      pushToast(err.message || "Toggle failed", true);
    }
  }

  async function confirmDelete() {
    if (readonly || !form.id) return;
    try {
      await apiFetch(`/api/v1/flows/${encodeURIComponent(form.id)}`, {
        method: "DELETE",
        body: { confirm_phrase: deletePhrase.trim() },
      });
      setDeleteModal(false);
      setDeletePhrase("");
      setForm(EMPTY_FLOW);
      setSelectedNodeID("n1");
      pushToast("Flow deleted");
      await loadFlows();
    } catch (err) {
      pushToast(err.message || "Delete failed", true);
    }
  }

  function addNode(type) {
    const nextIdx = form.nodes.length + 1;
    let idNum = nextIdx;
    while (form.nodes.some((n) => n.id === `n${idNum}`)) idNum++;
    const node = defaultNode(type, idNum);
    setForm({ ...form, nodes: [...form.nodes, node] });
    setSelectedNodeID(node.id);
  }

  function updateNode(nodeID, patch) {
    setForm({
      ...form,
      nodes: form.nodes.map((n) => (n.id === nodeID ? { ...n, ...patch } : n)),
    });
  }

  function removeNode(nodeID) {
    const kept = form.nodes.filter((n) => n.id !== nodeID);
    const nextEntry = form.entry_node_id === nodeID ? kept[0]?.id || "" : form.entry_node_id;
    setForm({ ...form, entry_node_id: nextEntry, nodes: kept });
    if (selectedNodeID === nodeID) setSelectedNodeID(kept[0]?.id || "");
  }

  const selectedNode = form.nodes.find((n) => n.id === selectedNodeID) || null;
  const edges = computeEdges(form.nodes);
  const svgHeight = Math.max(120, form.nodes.length * 76);

  return html`
    <section class="crm-flow-layout">
      <aside class="card stack">
        <div class="row-between">
          <strong>DM Flows (${flows.length})</strong>
          <button
            type="button"
            class="btn"
            onClick=${() => {
              setForm(EMPTY_FLOW);
              setSelectedNodeID("n1");
              setValidation(null);
            }}
          >
            New Flow
          </button>
        </div>

        <div class="card stack" data-section="flow-templates">
          <strong>1-Click Templates</strong>
          <div class="stack">
            ${FLOW_TEMPLATES.map(
              (tpl) => html`
                <button
                  key=${tpl.id}
                  type="button"
                  class="btn"
                  disabled=${readonly}
                  title=${tpl.description}
                  onClick=${() => applyTemplate(tpl)}
                >
                  ${tpl.title}
                </button>
              `
            )}
          </div>
        </div>

        ${loading
          ? html`<div class="muted">Loading flows…</div>`
          : flows.length === 0
          ? html`<div class="muted">No DM flows yet. Create one to get started.</div>`
          : flows.map(
              (fl) => html`
                <div key=${fl.id} class=${`card stack ${form.id === fl.id ? "crm-node-selected" : ""}`}>
                  <div class="row-between">
                    <strong>${fl.name || fl.id}</strong>
                    <span class=${`badge ${fl.enabled ? "badge-read" : "badge-local"}`}>
                      ${fl.enabled ? "LIVE" : "PAUSED"}
                    </span>
                  </div>
                  <div class="row">
                    <span class="badge badge-local">${fl.trigger_kind}</span>
                    <span class="mono muted">v${fl.current_version}</span>
                    <span class="muted">cap ${fl.hourly_cap}/h</span>
                  </div>
                  <div class="row-between">
                    <span class="muted">${fl.stats_started || 0} started / ${fl.stats_completed || 0} done</span>
                    <button type="button" class="btn" onClick=${() => selectFlow(fl)}>Open</button>
                  </div>
                </div>
              `
            )}
      </aside>

      <div class="stack">
        <form class="card stack" onSubmit=${handleSave}>
          <div class="row-between">
            <div class="row">
              <strong>${form.id ? `${form.name || form.id} (v${form.current_version})` : "New DM Flow"}</strong>
              ${form.id
                ? html`<span class=${`badge ${form.enabled ? "badge-read" : "badge-write"}`}>
                    ${form.enabled ? "ENABLED" : "DISABLED"}
                  </span>`
                : null}
            </div>
            <div class="row">
              <button type="submit" class="btn btn-primary" disabled=${readonly}>Save</button>
              ${form.id
                ? html`
                    <button type="button" class="btn" onClick=${handleValidate}>Validate</button>
                    <button type="button" class="btn" onClick=${() => setDrawer("simulate")}>Simulate</button>
                    <button type="button" class="btn" onClick=${openSessions}>Sessions</button>
                    <button
                      type="button"
                      class="btn"
                      disabled=${readonly}
                      onClick=${() => setToggleModal(true)}
                    >
                      ${form.enabled ? "Disable" : "Enable"}
                    </button>
                    <button
                      type="button"
                      class="btn btn-danger"
                      disabled=${readonly}
                      onClick=${() => setDeleteModal(true)}
                    >
                      Delete
                    </button>
                  `
                : null}
            </div>
          </div>

          ${validation
            ? html`
                <div class=${`crm-validation-banner ${validation.valid ? "crm-valid-ok" : "crm-valid-err"}`}>
                  <strong>${validation.valid ? "DAG Valid" : "Validation Errors"}</strong>
                  ${(validation.issues || []).map(
                    (iss, i) => html`<div key=${`v-${i}`} class="mono">
                      [${iss.severity}] ${iss.node_id ? `${iss.node_id}: ` : ""}${iss.code} — ${iss.message}
                    </div>`
                  )}
                </div>
              `
            : null}

          <div class="row">
            <div class="field">
              <label>Flow Name</label>
              <input
                class="input"
                type="text"
                value=${form.name}
                placeholder="Reels Guide Capture"
                onInput=${(e) => setForm({ ...form, name: e.target.value })}
              />
            </div>
            <div class="field">
              <label>Account ID</label>
              <input
                class="input"
                type="text"
                value=${form.account_id}
                placeholder="ig_account_id"
                onInput=${(e) => setForm({ ...form, account_id: e.target.value })}
              />
            </div>
            <div class="field">
              <label>Trigger Kind</label>
              <select
                class="select"
                value=${form.trigger_kind}
                onChange=${(e) => setForm({ ...form, trigger_kind: e.target.value })}
              >
                <option value="comment_keyword">comment_keyword</option>
                <option value="dm_keyword">dm_keyword</option>
                <option value="ice_breaker">ice_breaker</option>
              </select>
            </div>
            <div class="field">
              <label>Keywords (comma)</label>
              <input
                class="input"
                type="text"
                value=${form.keywords}
                onInput=${(e) => setForm({ ...form, keywords: e.target.value })}
              />
            </div>
            <div class="field">
              <label>Hourly Cap (1..700)</label>
              <input
                class="input"
                type="number"
                min="1"
                max="700"
                value=${form.hourly_cap}
                onInput=${(e) => setForm({ ...form, hourly_cap: Number(e.target.value) })}
              />
            </div>
            <div class="field">
              <label>Entry Node</label>
              <select
                class="select"
                value=${form.entry_node_id}
                onChange=${(e) => setForm({ ...form, entry_node_id: e.target.value })}
              >
                ${form.nodes.map((n) => html`<option key=${n.id} value=${n.id}>${n.id} (${n.type})</option>`)}
              </select>
            </div>
          </div>
        </form>

        <div class="card stack">
          <div class="row-between">
            <strong>Visual DAG Canvas (${form.nodes.length}/50 nodes)</strong>
            <div class="row">
              ${NODE_TYPES.map(
                (nt) => html`
                  <button
                    key=${nt.type}
                    type="button"
                    class="btn"
                    disabled=${readonly || form.nodes.length >= 50}
                    onClick=${() => addNode(nt.type)}
                  >
                    + ${nt.label}
                  </button>
                `
              )}
            </div>
          </div>

          <div class="crm-canvas-grid">
            <div class="crm-canvas-wrap">
              <svg class="crm-svg-edges" viewBox=${`0 0 64 ${svgHeight}`} aria-hidden="true">
                ${edges.map((ed, i) => {
                  const y1 = ed.fromIdx * 76 + 34;
                  const y2 = ed.toIdx * 76 + 34;
                  const cx = ed.toIdx > ed.fromIdx ? 52 : 16;
                  return html`<path
                    key=${`e-${i}`}
                    class="crm-edge-path"
                    d=${`M 8 ${y1} Q ${cx} ${(y1 + y2) / 2} 8 ${y2}`}
                  />`;
                })}
              </svg>

              <div class="crm-node-list">
                ${form.nodes.map(
                  (n) => html`
                    <div
                      key=${n.id}
                      class=${`crm-node-card ${selectedNodeID === n.id ? "crm-node-selected" : ""}`}
                      onClick=${() => setSelectedNodeID(n.id)}
                    >
                      <div class="row-between">
                        <div class="row">
                          <span class="mono"><strong>${n.id}</strong></span>
                          <span class="badge badge-local">${n.type}</span>
                          ${form.entry_node_id === n.id
                            ? html`<span class="badge badge-read">ENTRY</span>`
                            : null}
                        </div>
                        <button
                          type="button"
                          class="btn"
                          disabled=${readonly || form.nodes.length <= 1}
                          onClick=${(e) => {
                            e.stopPropagation();
                            removeNode(n.id);
                          }}
                        >
                          Remove
                        </button>
                      </div>
                      <div class="muted crm-node-summary">${nodeSummary(n)}</div>
                    </div>
                  `
                )}
              </div>
            </div>

            <div class="card stack">
              <strong>Node Editor ${selectedNode ? `(${selectedNode.id}: ${selectedNode.type})` : ""}</strong>
              ${!selectedNode
                ? html`<div class="muted">Select a node on the canvas to edit it.</div>`
                : html`
                    ${selectedNode.type === "send"
                      ? html`
                          <div class="field">
                            <label>Message Text</label>
                            <textarea
                              class="textarea"
                              value=${selectedNode.text || ""}
                              onInput=${(e) => updateNode(selectedNode.id, { text: e.target.value })}
                            ></textarea>
                          </div>
                        `
                      : null}

                    ${selectedNode.type === "quick_reply_wait"
                      ? (() => {
                          const buttons = Array.isArray(selectedNode.buttons)
                            ? selectedNode.buttons
                            : Array.isArray(selectedNode.branches)
                            ? selectedNode.branches
                            : [];
                          const setButtons = (nextButtons) =>
                            updateNode(selectedNode.id, { buttons: nextButtons, branches: undefined });
                          return html`
                            <div class="field">
                              <label>Message Text</label>
                              <textarea
                                class="textarea"
                                value=${selectedNode.text ?? selectedNode.prompt ?? ""}
                                onInput=${(e) =>
                                  updateNode(selectedNode.id, { text: e.target.value, prompt: undefined })}
                              ></textarea>
                            </div>
                            <div class="stack">
                              <div class="row-between">
                                <label class="muted">Quick Reply Buttons (1..13, title <= 20 chars, payload tim_qr:*)</label>
                                <button
                                  type="button"
                                  class="btn"
                                  disabled=${readonly || buttons.length >= 13}
                                  onClick=${() =>
                                    setButtons([
                                      ...buttons,
                                      {
                                        title: "Option",
                                        payload: `tim_qr:opt_${buttons.length + 1}`,
                                        next_node_id: "",
                                      },
                                    ])}
                                >
                                  + Button
                                </button>
                              </div>
                              ${buttons.map(
                                (b, bi) => html`
                                  <div key=${`b-${bi}`} class="row">
                                    <input
                                      class="input"
                                      maxLength="20"
                                      placeholder="Title (<=20)"
                                      value=${b.title || ""}
                                      onInput=${(e) => {
                                        const next = [...buttons];
                                        next[bi] = { ...b, title: e.target.value };
                                        setButtons(next);
                                      }}
                                    />
                                    <input
                                      class="input mono"
                                      placeholder="tim_qr:payload"
                                      value=${b.payload || ""}
                                      onInput=${(e) => {
                                        const next = [...buttons];
                                        next[bi] = { ...b, payload: e.target.value };
                                        setButtons(next);
                                      }}
                                    />
                                    <input
                                      class="input mono"
                                      placeholder="next_node_id"
                                      value=${b.next_node_id || ""}
                                      onInput=${(e) => {
                                        const next = [...buttons];
                                        next[bi] = { ...b, next_node_id: e.target.value };
                                        setButtons(next);
                                      }}
                                    />
                                    <button
                                      type="button"
                                      class="btn"
                                      disabled=${readonly || buttons.length <= 1}
                                      aria-label=${`Remove button ${b.title || bi + 1}`}
                                      onClick=${() => setButtons(buttons.filter((_, idx) => idx !== bi))}
                                    >
                                      Remove
                                    </button>
                                  </div>
                                `
                              )}
                            </div>
                          `;
                        })()
                      : null}

                    ${selectedNode.type === "capture_email"
                      ? html`
                          <div class="field">
                            <label>Prompt</label>
                            <input
                              class="input"
                              type="text"
                              value=${selectedNode.prompt || ""}
                              onInput=${(e) => updateNode(selectedNode.id, { prompt: e.target.value })}
                            />
                          </div>
                          <div class="field">
                            <label>Explicit Consent Notice (Required)</label>
                            <textarea
                              class="textarea"
                              value=${selectedNode.consent_notice || ""}
                              onInput=${(e) => updateNode(selectedNode.id, { consent_notice: e.target.value })}
                            ></textarea>
                          </div>
                        `
                      : null}

                    ${selectedNode.type === "tag"
                      ? (() => {
                          const existingTags = Array.isArray(selectedNode.tags)
                            ? selectedNode.tags
                            : selectedNode.tag
                            ? [selectedNode.tag]
                            : [];
                          const rawTags =
                            selectedNode.id in tagDraftByNode
                              ? tagDraftByNode[selectedNode.id]
                              : existingTags.join(", ");
                          return html`
                            <div class="row">
                              <div class="field">
                                <label>Action</label>
                                <select
                                  class="select"
                                  value=${selectedNode.action || "add"}
                                  onChange=${(e) => updateNode(selectedNode.id, { action: e.target.value })}
                                >
                                  <option value="add">add</option>
                                  <option value="remove">remove</option>
                                </select>
                              </div>
                              <div class="field">
                                <label>Tags (comma-separated)</label>
                                <input
                                  class="input"
                                  type="text"
                                  placeholder="lead_magnet, email_captured"
                                  value=${rawTags}
                                  onInput=${(e) => {
                                    const raw = e.target.value;
                                    setTagDraftByNode({ ...tagDraftByNode, [selectedNode.id]: raw });
                                    const tags = raw
                                      .split(",")
                                      .map((s) => s.trim())
                                      .filter(Boolean);
                                    updateNode(selectedNode.id, { tags, tag: undefined });
                                  }}
                                />
                              </div>
                            </div>
                          `;
                        })()
                      : null}

                    ${selectedNode.type === "delay_in_window"
                      ? (() => {
                          const delaySeconds =
                            selectedNode.delay_seconds !== undefined
                              ? Number(selectedNode.delay_seconds)
                              : Number(selectedNode.delay_minutes)
                              ? Number(selectedNode.delay_minutes) * 60
                              : 900;
                          return html`
                            <div class="field">
                              <label>Delay Seconds (1..82800, max 23h — ${formatDelayLabel(delaySeconds)})</label>
                              <input
                                class="input"
                                type="number"
                                min="1"
                                max="82800"
                                step="1"
                                value=${delaySeconds}
                                onInput=${(e) => {
                                  const parsed = Math.max(1, Math.min(82800, Math.round(Number(e.target.value) || 0)));
                                  updateNode(selectedNode.id, { delay_seconds: parsed, delay_minutes: undefined });
                                }}
                              />
                            </div>
                          `;
                        })()
                      : null}

                    ${selectedNode.type === "webhook_emit"
                      ? html`
                          <div class="field">
                            <label>HTTPS Target URL</label>
                            <input
                              class="input mono"
                              type="url"
                              placeholder="https://hooks.example.com/crm"
                              value=${selectedNode.url || ""}
                              onInput=${(e) => updateNode(selectedNode.id, { url: e.target.value })}
                            />
                          </div>
                          <div class="row">
                            <div class="field">
                              <label>Payload Preset</label>
                              <select
                                class="select"
                                value=${selectedNode.preset || "generic"}
                                onChange=${(e) => updateNode(selectedNode.id, { preset: e.target.value })}
                              >
                                <option value="generic">Generic</option>
                                <option value="n8n">n8n</option>
                                <option value="make">Make</option>
                                <option value="hubspot">HubSpot</option>
                                <option value="google_sheets">Google Sheets</option>
                              </select>
                            </div>
                            <div class="field">
                              <label>Signing Secret Vault Key</label>
                              <input
                                class="input mono"
                                type="text"
                                value=${selectedNode.secret_vault_key || ""}
                                onInput=${(e) => updateNode(selectedNode.id, { secret_vault_key: e.target.value })}
                              />
                            </div>
                          </div>
                        `
                      : null}

                    ${selectedNode.type === "handoff_human"
                      ? html`
                          <div class="field">
                            <label>Handoff Reason (Terminal Node)</label>
                            <input
                              class="input"
                              type="text"
                              placeholder="vip_high_ticket_intake"
                              value=${selectedNode.reason ?? selectedNode.note ?? ""}
                              onInput=${(e) =>
                                updateNode(selectedNode.id, { reason: e.target.value, note: undefined })}
                            />
                          </div>
                          <div class="field">
                            <label>Handoff Message (Sent to Contact)</label>
                            <textarea
                              class="textarea"
                              placeholder="Thanks! Your conversation has been routed to our team."
                              value=${selectedNode.message || ""}
                              onInput=${(e) => updateNode(selectedNode.id, { message: e.target.value })}
                            ></textarea>
                          </div>
                        `
                      : null}

                    ${selectedNode.type !== "handoff_human" && selectedNode.type !== "quick_reply_wait"
                      ? html`
                          <div class="field">
                            <label>Next Node</label>
                            <select
                              class="select"
                              value=${selectedNode.next_node_id || ""}
                              onChange=${(e) => updateNode(selectedNode.id, { next_node_id: e.target.value })}
                            >
                              <option value="">(End of flow)</option>
                              ${form.nodes
                                .filter((o) => o.id !== selectedNode.id)
                                .map((o) => html`<option key=${o.id} value=${o.id}>${o.id} (${o.type})</option>`)}
                            </select>
                          </div>
                        `
                      : null}

                    ${selectedNode.type === "quick_reply_wait" || selectedNode.type === "capture_email"
                      ? html`
                          <div class="field">
                            <label>Fallback Node (after max retries)</label>
                            <select
                              class="select"
                              value=${selectedNode.fallback_node_id || ""}
                              onChange=${(e) => updateNode(selectedNode.id, { fallback_node_id: e.target.value })}
                            >
                              <option value="">(None)</option>
                              ${form.nodes
                                .filter((o) => o.id !== selectedNode.id)
                                .map((o) => html`<option key=${o.id} value=${o.id}>${o.id} (${o.type})</option>`)}
                            </select>
                          </div>
                        `
                      : null}
                  `}
            </div>
          </div>
        </div>
      </div>

      ${drawer === "simulate"
        ? html`
            <div class="crm-drawer card stack" role="dialog" aria-modal="true" aria-label="Dry-Run Simulator">
              <div class="row-between">
                <strong>Dry-Run Simulator (0 Meta / 0 HTTP calls)</strong>
                <button type="button" class="btn" onClick=${() => setDrawer("")}>Close</button>
              </div>
              <div class="stack">
                ${simEvents.map(
                  (ev, i) => html`
                    <div key=${`sim-${i}`} class="row">
                      <select
                        class="select"
                        value=${ev.kind}
                        onChange=${(e) => {
                          const next = [...simEvents];
                          next[i] = { ...ev, kind: e.target.value };
                          setSimEvents(next);
                        }}
                      >
                        <option value="comment">comment</option>
                        <option value="dm">dm</option>
                        <option value="quick_reply">quick_reply</option>
                        <option value="timer">timer</option>
                      </select>
                      <input
                        class="input"
                        placeholder="text or payload"
                        value=${ev.kind === "quick_reply" ? ev.payload : ev.text}
                        onInput=${(e) => {
                          const next = [...simEvents];
                          next[i] = ev.kind === "quick_reply" ? { ...ev, payload: e.target.value } : { ...ev, text: e.target.value };
                          setSimEvents(next);
                        }}
                      />
                      <button
                        type="button"
                        class="btn"
                        aria-label=${`Remove event ${i + 1}`}
                        onClick=${() => setSimEvents(simEvents.filter((_, idx) => idx !== i))}
                      >
                        Remove
                      </button>
                    </div>
                  `
                )}
                <div class="row">
                  <button
                    type="button"
                    class="btn"
                    onClick=${() => setSimEvents([...simEvents, { kind: "dm", text: "", payload: "" }])}
                  >
                    + Add Event
                  </button>
                  <button type="button" class="btn btn-primary" onClick=${handleSimulate}>
                    Run Dry-Run Simulation
                  </button>
                </div>
              </div>

              ${simResult
                ? html`
                    <div class="stack">
                      <div class="row">
                        <span class="badge badge-read">Final: ${simResult.final_status}</span>
                        <span class="badge badge-local">Meta calls: ${simResult.meta_calls || 0}</span>
                        <span class="badge badge-local">Outbox HTTP: ${simResult.outbox_http_calls || 0}</span>
                      </div>
                      ${(simResult.steps || []).map((st) => {
                        const preview = st.outbound_preview ? untrustedText(st.outbound_preview) : null;
                        return html`
                          <div key=${`st-${st.step}`} class="card stack">
                            <div class="row-between">
                              <span class="mono">Step ${st.step}: ${st.node_id} (${st.node_type})</span>
                              <span class="badge badge-local">${st.status}</span>
                            </div>
                            ${st.policy_check ? html`<div class="muted">Policy: ${st.policy_check}</div>` : null}
                            ${preview && preview.text
                              ? html`<div class="preview-box" data-untrusted="meta">
                                  <span class="badge badge-untrusted" data-untrusted="meta">Meta Preview</span>
                                  <div>${preview.text}</div>
                                </div>`
                              : null}
                            ${st.error ? html`<div class="badge badge-destructive">${st.error}</div>` : null}
                          </div>
                        `;
                      })}
                      ${Array.isArray(simResult.webhook_json) && simResult.webhook_json.length > 0
                        ? html`
                            <div class="stack">
                              <strong>Rendered Webhook JSON</strong>
                              <pre class="crm-json-pre mono">${JSON.stringify(simResult.webhook_json, null, 2)}</pre>
                            </div>
                          `
                        : null}
                    </div>
                  `
                : null}
            </div>
          `
        : null}

      ${drawer === "sessions"
        ? html`
            <div class="crm-drawer card stack" role="dialog" aria-modal="true" aria-label="Active and Recent Sessions">
              <div class="row-between">
                <strong>Active & Recent Sessions (${sessions.length})</strong>
                <div class="row">
                  <button type="button" class="btn" onClick=${openSessions}>Refresh</button>
                  <button type="button" class="btn" onClick=${() => setDrawer("")}>Close</button>
                </div>
              </div>
              ${sessions.length === 0
                ? html`<div class="muted">No sessions recorded for this flow yet.</div>`
                : sessions.map((s) => {
                    const handle = untrustedText(s.contact_handle);
                    const cd = formatWindowCountdown(s.window_expires_at, nowMs);
                    return html`
                      <div key=${s.id} class="card stack">
                        <div class="row-between">
                          <span class="row">
                            <span class="badge badge-untrusted" data-untrusted="meta">Meta</span>
                            <strong data-untrusted="meta">${handle.text || s.contact_id}</strong>
                          </span>
                          <span class=${`badge ${cd.expired ? "badge-destructive" : "badge-read"} crm-countdown`}>
                            ${cd.label}
                          </span>
                        </div>
                        <div class="row">
                          <span class="badge badge-local">${s.status}</span>
                          <span class="mono muted">node: ${s.current_node_id}</span>
                          <span class="mono muted">v${s.flow_version}</span>
                          ${s.masked_email ? html`<span class="mono muted">${s.masked_email}</span>` : null}
                        </div>
                        <div class="muted">Updated ${formatDateTime(s.updated_at)}</div>
                      </div>
                    `;
                  })}
            </div>
          `
        : null}

      ${toggleModal
        ? html`
            <div
              class="modal-backdrop"
              onClick=${(e) => {
                if (e.target === e.currentTarget) setToggleModal(false);
              }}
            >
              <div class="modal-card stack" role="dialog" aria-modal="true" aria-label="Toggle DM Flow">
                <strong>${form.enabled ? "Disable Live DM Flow?" : "Enable Live DM Flow?"}</strong>
                <p class="muted">
                  ${form.enabled
                    ? "Disabling stops new triggers while in-flight sessions finish cleanly."
                    : "Enabling activates automated Instagram DM replies within Meta's strict 24h window and hourly cap."}
                </p>
                <div class="row-between">
                  <button type="button" class="btn" onClick=${() => setToggleModal(false)}>Cancel</button>
                  <button type="button" class="btn btn-primary" onClick=${confirmToggle}>
                    Confirm ${form.enabled ? "Disable" : "Enable"}
                  </button>
                </div>
              </div>
            </div>
          `
        : null}

      ${deleteModal
        ? html`
            <div
              class="modal-backdrop"
              onClick=${(e) => {
                if (e.target === e.currentTarget) setDeleteModal(false);
              }}
            >
              <div class="modal-card stack" role="dialog" aria-modal="true" aria-label="Delete DM Flow">
                <strong>Delete DM Flow</strong>
                <p class="muted">
                  Type <code class="mono">DELETE</code> to permanently delete flow <code class="mono">${form.id}</code> and cancel active sessions.
                </p>
                <input
                  class="input mono"
                  type="text"
                  placeholder="Type DELETE"
                  value=${deletePhrase}
                  onInput=${(e) => setDeletePhrase(e.target.value)}
                />
                <div class="row-between">
                  <button type="button" class="btn" onClick=${() => setDeleteModal(false)}>Cancel</button>
                  <button
                    type="button"
                    class="btn btn-danger"
                    disabled=${deletePhrase.trim() !== "DELETE" && deletePhrase.trim() !== form.id}
                    onClick=${confirmDelete}
                  >
                    Delete Flow
                  </button>
                </div>
              </div>
            </div>
          `
        : null}
    </section>
  `;
}
