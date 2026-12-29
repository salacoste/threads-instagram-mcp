/**
 * Turnkey Meta-policy-compliant Instagram DM Flow blueprints (STORY-36-03 / FR-331)
 * and Calendar-to-Flow attach payload builder.
 *
 * Every blueprint is statically validated against crm.ValidateDAG in flow_templates_test.go:
 * - comment_keyword entry node is a plain-text Private Reply (entering awaiting_first_reply)
 * - honest Follow-Gate quick replies (no fake follower-check claims)
 * - explicit GDPR/opt-in consent_notice on capture_email
 * - strict <= 23h delay budget and acyclic DAG
 */

export const FLOW_TEMPLATES = /*FLOW_TEMPLATES_JSON_START*/[
  {
    "id": "lead_magnet",
    "title": "Lead Magnet",
    "description": "Comment trigger -> Private Reply -> Honest 'I Followed' Quick Reply -> Consented Email -> Asset Link -> n8n Webhook.",
    "trigger_kind": "comment_keyword",
    "trigger_config": {
      "media_id": "*",
      "match_mode": "word",
      "keywords": ["GUIDE", "LINK"]
    },
    "hourly_cap": 200,
    "entry_node_id": "n_entry",
    "dag": {
      "nodes": [
        {
          "id": "n_entry",
          "type": "send",
          "text": "Thanks for commenting! Reply here to unlock the free guide.",
          "next_node_id": "n_follow_check"
        },
        {
          "id": "n_follow_check",
          "type": "quick_reply_wait",
          "text": "Follow our page so you don't miss future drops, then tap below to continue.",
          "max_retries": 2,
          "buttons": [
            {
              "title": "I Followed!",
              "payload": "tim_qr:followed",
              "next_node_id": "n_email"
            },
            {
              "title": "Just the Guide",
              "payload": "tim_qr:skip_follow",
              "next_node_id": "n_email"
            }
          ],
          "fallback_node_id": "n_email"
        },
        {
          "id": "n_email",
          "type": "capture_email",
          "prompt": "What email address should we send the guide to?",
          "consent_notice": "By sharing your email, you consent to receive the requested guide and occasional updates. Reply STOP to opt out anytime.",
          "save_var": "lead_email",
          "retry_prompt": "Please reply with a valid email address (for example, name@example.com).",
          "max_retries": 2,
          "next_node_id": "n_tag_lead",
          "fallback_node_id": "n_deliver_asset"
        },
        {
          "id": "n_tag_lead",
          "type": "tag",
          "action": "add",
          "tags": ["lead_magnet", "email_captured"],
          "next_node_id": "n_deliver_asset"
        },
        {
          "id": "n_deliver_asset",
          "type": "send",
          "text": "You're all set! Download your guide here: https://example.test/guide",
          "next_node_id": "n_webhook_n8n"
        },
        {
          "id": "n_webhook_n8n",
          "type": "webhook_emit",
          "url": "https://n8n.example.test/webhook/lead-magnet",
          "preset": "n8n",
          "custom_fields": {
            "template": "lead_magnet"
          }
        }
      ]
    }
  },
  {
    "id": "interactive_quiz",
    "title": "Interactive Quiz",
    "description": "Comment trigger -> Private Reply -> 3-Way Quick-Reply Branch -> Tag Contact -> HubSpot Webhook.",
    "trigger_kind": "comment_keyword",
    "trigger_config": {
      "media_id": "*",
      "match_mode": "word",
      "keywords": ["QUIZ"]
    },
    "hourly_cap": 200,
    "entry_node_id": "n_entry",
    "dag": {
      "nodes": [
        {
          "id": "n_entry",
          "type": "send",
          "text": "Ready for the 1-question creator quiz? Reply here to start!",
          "next_node_id": "n_quiz_q1"
        },
        {
          "id": "n_quiz_q1",
          "type": "quick_reply_wait",
          "text": "What is your #1 goal for Instagram this quarter?",
          "max_retries": 2,
          "buttons": [
            {
              "title": "Growth & Reach",
              "payload": "tim_qr:quiz_growth",
              "next_node_id": "n_tag_growth"
            },
            {
              "title": "Monetization",
              "payload": "tim_qr:quiz_revenue",
              "next_node_id": "n_tag_revenue"
            },
            {
              "title": "Automation",
              "payload": "tim_qr:quiz_auto",
              "next_node_id": "n_tag_auto"
            }
          ],
          "fallback_node_id": "n_send_result"
        },
        {
          "id": "n_tag_growth",
          "type": "tag",
          "action": "add",
          "tags": ["quiz_completed", "goal_growth"],
          "next_node_id": "n_send_result"
        },
        {
          "id": "n_tag_revenue",
          "type": "tag",
          "action": "add",
          "tags": ["quiz_completed", "goal_monetization"],
          "next_node_id": "n_send_result"
        },
        {
          "id": "n_tag_auto",
          "type": "tag",
          "action": "add",
          "tags": ["quiz_completed", "goal_automation"],
          "next_node_id": "n_send_result"
        },
        {
          "id": "n_send_result",
          "type": "send",
          "text": "Thanks for taking the quiz! We've matched your goal and sent your tailored playbook.",
          "next_node_id": "n_webhook_hubspot"
        },
        {
          "id": "n_webhook_hubspot",
          "type": "webhook_emit",
          "url": "https://hooks.example.test/hubspot/interactive-quiz",
          "preset": "hubspot",
          "custom_fields": {
            "template": "interactive_quiz"
          }
        }
      ]
    }
  },
  {
    "id": "vip_support",
    "title": "VIP Support / High-Ticket Intake",
    "description": "Comment trigger -> Private Reply -> Qualification Quick Reply -> Human Handoff to Studio Inbox.",
    "trigger_kind": "comment_keyword",
    "trigger_config": {
      "media_id": "*",
      "match_mode": "word",
      "keywords": ["VIP", "APPLY"]
    },
    "hourly_cap": 100,
    "entry_node_id": "n_entry",
    "dag": {
      "nodes": [
        {
          "id": "n_entry",
          "type": "send",
          "text": "Thanks for reaching out about our VIP program! Reply here to answer one quick question.",
          "next_node_id": "n_qualify"
        },
        {
          "id": "n_qualify",
          "type": "quick_reply_wait",
          "text": "When are you looking to get started?",
          "max_retries": 2,
          "buttons": [
            {
              "title": "Ready Now",
              "payload": "tim_qr:vip_ready",
              "next_node_id": "n_tag_vip"
            },
            {
              "title": "Next 30 Days",
              "payload": "tim_qr:vip_30d",
              "next_node_id": "n_tag_nurture"
            }
          ],
          "fallback_node_id": "n_handoff"
        },
        {
          "id": "n_tag_vip",
          "type": "tag",
          "action": "add",
          "tags": ["vip_intake", "high_intent"],
          "next_node_id": "n_handoff"
        },
        {
          "id": "n_tag_nurture",
          "type": "tag",
          "action": "add",
          "tags": ["vip_intake", "timeline_30d"],
          "next_node_id": "n_handoff"
        },
        {
          "id": "n_handoff",
          "type": "handoff_human",
          "reason": "vip_high_ticket_intake",
          "message": "Thanks! Your conversation has been routed to our team in Studio Inbox — a specialist will follow up directly."
        }
      ]
    }
  }
]/*FLOW_TEMPLATES_JSON_END*/;

/**
 * Looks up a built-in DM flow template by id.
 * @param {string} templateId
 */
export function getFlowTemplate(templateId) {
  return FLOW_TEMPLATES.find((tpl) => tpl.id === templateId) || null;
}

/**
 * Builds a POST /api/v1/flows payload that attaches a template (or existing flow draft)
 * to a scheduled Instagram post via pending_op_id so AutoBinder binds the minted media_id
 * and activates the flow automatically upon PUBLISHED transition.
 *
 * @param {object} templateOrFlow
 * @param {{ accountId: string, pendingOpId: string, name?: string }} opts
 */
export function buildCalendarFlowAttachPayload(templateOrFlow, opts) {
  const src =
    typeof templateOrFlow === "string"
      ? getFlowTemplate(templateOrFlow)
      : templateOrFlow;
  if (!src) {
    throw new Error("flow template is required");
  }
  const accountId = String(opts?.accountId || "").trim();
  const pendingOpId = String(opts?.pendingOpId || "").trim();
  if (!accountId || !pendingOpId) {
    throw new Error("accountId and pendingOpId are required");
  }
  const clonedConfig = Object.assign({}, src.trigger_config || {}, {
    media_id: "",
  });
  return {
    account_id: accountId,
    name: String(opts?.name || src.title || src.name || "Scheduled Flow").trim(),
    trigger_kind: src.trigger_kind,
    trigger_config: clonedConfig,
    hourly_cap: src.hourly_cap || 200,
    entry_node_id: src.entry_node_id,
    pending_op_id: pendingOpId,
    dag: JSON.parse(JSON.stringify(src.dag)),
  };
}
