import { ANALYTICS_CONSTANTS } from "./types";

export interface LogsFilterState {
  limit: number;
  offset: number;
  api_key_id: string;
  provider: string;
  model: string;
  status: string;
  pii_action: string;
  request_id: string;
  from: string;
  to: string;
}

export const DEFAULT_LOGS_FILTERS: LogsFilterState = {
  limit: ANALYTICS_CONSTANTS.DEFAULT_LOGS_LIMIT,
  offset: 0,
  api_key_id: "",
  provider: "",
  model: "",
  status: "",
  pii_action: "",
  request_id: "",
  from: "",
  to: "",
};

export const PAGE_SIZE_OPTIONS = [25, 50, 100, 200] as const;

const RFC3339_PATTERN =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;

const ALLOWED_PII_ACTIONS = new Set(["none", "off", "block", "blocked", "redact", "redacted"]);
const utf8Encoder = new TextEncoder();

function byteLength(s: string): number {
  return utf8Encoder.encode(s).byteLength;
}

export function buildLogsQuery(
  filters: LogsFilterState
):
  | { ok: true; queryString: string }
  | { ok: false; fieldErrors: Record<string, string> } {
  const fieldErrors: Record<string, string> = {};
  const params = new URLSearchParams();

  if (
    !Number.isInteger(filters.limit) ||
    filters.limit < 1 ||
    filters.limit > ANALYTICS_CONSTANTS.MAX_LOGS_LIMIT
  ) {
    fieldErrors.limit = "Limit must be an integer between 1 and 200.";
  } else {
    params.set("limit", String(filters.limit));
  }

  if (
    !Number.isInteger(filters.offset) ||
    filters.offset < 0 ||
    filters.offset > ANALYTICS_CONSTANTS.MAX_LOGS_OFFSET
  ) {
    fieldErrors.offset = "Offset must be an integer between 0 and 100000.";
  } else {
    params.set("offset", String(filters.offset));
  }

  const checkText = (field: keyof Pick<LogsFilterState, "api_key_id" | "provider" | "model" | "request_id">) => {
    const val = filters[field].trim();
    if (!val) return;
    if (byteLength(val) > ANALYTICS_CONSTANTS.MAX_FILTER_FIELD_BYTES) {
      fieldErrors[field] = `Must not exceed ${ANALYTICS_CONSTANTS.MAX_FILTER_FIELD_BYTES} bytes.`;
      return;
    }
    params.set(field, val);
  };

  checkText("api_key_id");
  checkText("provider");
  checkText("model");
  checkText("request_id");

  const status = filters.status.trim().toLowerCase();
  if (status) {
    const isClass = status === "2xx" || status === "3xx" || status === "4xx" || status === "5xx";
    const isCode = /^\d{3}$/.test(status) && Number(status) >= 100 && Number(status) <= 599;
    if (!isClass && !isCode) {
      fieldErrors.status = "Enter an HTTP code (100-599) or class (2xx, 3xx, 4xx, 5xx).";
    } else {
      params.set("status", status);
    }
  }

  const piiAction = filters.pii_action.trim().toLowerCase();
  if (piiAction) {
    if (!ALLOWED_PII_ACTIONS.has(piiAction)) {
      fieldErrors.pii_action = "Must be one of none, off, blocked, or redacted.";
    } else {
      params.set("pii_action", piiAction);
    }
  }

  const fromStr = filters.from.trim();
  let fromMs: number | null = null;
  if (fromStr) {
    if (!RFC3339_PATTERN.test(fromStr) || Number.isNaN(Date.parse(fromStr))) {
      fieldErrors.from = "Use a valid RFC3339 timestamp (e.g. 2026-12-30T00:00:00Z).";
    } else {
      fromMs = Date.parse(fromStr);
      params.set("from", fromStr);
    }
  }

  const toStr = filters.to.trim();
  let toMs: number | null = null;
  if (toStr) {
    if (!RFC3339_PATTERN.test(toStr) || Number.isNaN(Date.parse(toStr))) {
      fieldErrors.to = "Use a valid RFC3339 timestamp (e.g. 2026-12-30T23:59:59Z).";
    } else {
      toMs = Date.parse(toStr);
      params.set("to", toStr);
    }
  }

  if (fromMs !== null && toMs !== null && toMs < fromMs) {
    fieldErrors.to = "End timestamp must be on or after start timestamp.";
  }

  if (Object.keys(fieldErrors).length > 0) {
    return { ok: false, fieldErrors };
  }

  return { ok: true, queryString: params.toString() };
}
