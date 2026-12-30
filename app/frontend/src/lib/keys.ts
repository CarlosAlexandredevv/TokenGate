import { API_KEY_CONSTANTS, type CreateKeyPayload, type PIIPolicy } from "./types";

const utf8Encoder = new TextEncoder();
const USD_PATTERN = /^\d+(\.\d{1,6})?$/;
const POSITIVE_INT_PATTERN = /^\d+$/;
const RFC3339_PATTERN =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;

export interface CreateKeyFormInput {
  tenant_id: string;
  name: string;
  allowed_models: string;
  rpm_limit: string;
  tpm_limit: string;
  monthly_budget_usd: string;
  pii_policy: string;
  expires_at: string;
}

export const EMPTY_CREATE_KEY_FORM: CreateKeyFormInput = {
  tenant_id: "",
  name: "",
  allowed_models: "",
  rpm_limit: "",
  tpm_limit: "",
  monthly_budget_usd: "",
  pii_policy: "",
  expires_at: "",
};

function byteLength(s: string): number {
  return utf8Encoder.encode(s).byteLength;
}

/**
 * Converts a USD decimal string into integer micro-USD without floating-point rounding drift.
 * Accepts up to 6 fractional digits and enforces 1..9_000_000_000_000 micro-USD.
 */
export function parseUSDToMicroUSD(
  raw: string
): { ok: true; value: number } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (!USD_PATTERN.test(trimmed)) {
    return {
      ok: false,
      error: "Enter a positive USD amount with up to 6 decimal places.",
    };
  }
  const [dollarsPart, fracPart = ""] = trimmed.split(".");
  const paddedFrac = fracPart.padEnd(6, "0");
  const microBig = BigInt(dollarsPart) * BigInt(1_000_000) + BigInt(paddedFrac);
  if (microBig <= BigInt(0) || microBig > BigInt(API_KEY_CONSTANTS.MAX_BUDGET_MICRO_USD)) {
    return {
      ok: false,
      error: "Monthly budget must be between $0.000001 and $9,000,000.00.",
    };
  }
  return { ok: true, value: Number(microBig) };
}

function parseOptionalPositiveInt(
  raw: string,
  label: string
): { ok: true; value?: number } | { ok: false; error: string } {
  const trimmed = raw.trim();
  if (!trimmed) {
    return { ok: true };
  }
  if (!POSITIVE_INT_PATTERN.test(trimmed)) {
    return {
      ok: false,
      error: `${label} must be an integer between 1 and ${API_KEY_CONSTANTS.MAX_RATE_LIMIT}.`,
    };
  }
  const num = Number(trimmed);
  if (!Number.isSafeInteger(num) || num <= 0 || num > API_KEY_CONSTANTS.MAX_RATE_LIMIT) {
    return {
      ok: false,
      error: `${label} must be an integer between 1 and ${API_KEY_CONSTANTS.MAX_RATE_LIMIT}.`,
    };
  }
  return { ok: true, value: num };
}

export function validateCreateKeyInput(
  input: CreateKeyFormInput,
  nowMs: number = Date.now()
):
  | { ok: true; payload: CreateKeyPayload }
  | { ok: false; fieldErrors: Record<string, string> } {
  const fieldErrors: Record<string, string> = {};

  const tenantId = input.tenant_id.trim();
  if (!tenantId || byteLength(tenantId) > API_KEY_CONSTANTS.MAX_FIELD_BYTES) {
    fieldErrors.tenant_id = "Tenant ID is required and must not exceed 128 bytes.";
  }

  const name = input.name.trim();
  if (!name || byteLength(name) > API_KEY_CONSTANTS.MAX_FIELD_BYTES) {
    fieldErrors.name = "Key name is required and must not exceed 128 bytes.";
  }

  const rawModels = input.allowed_models
    .split(/[\n,]+/)
    .map((m) => m.trim())
    .filter((m) => m.length > 0);
  const dedupedModels: string[] = [];
  const seen = new Set<string>();
  for (const m of rawModels) {
    if (byteLength(m) > API_KEY_CONSTANTS.MAX_FIELD_BYTES) {
      fieldErrors.allowed_models = "Each allowed model entry must not exceed 128 bytes.";
      break;
    }
    if (!seen.has(m)) {
      seen.add(m);
      dedupedModels.push(m);
    }
  }
  if (dedupedModels.length > API_KEY_CONSTANTS.MAX_ALLOWED_MODELS) {
    fieldErrors.allowed_models = `Allowed models must contain at most ${API_KEY_CONSTANTS.MAX_ALLOWED_MODELS} entries.`;
  }

  const rpm = parseOptionalPositiveInt(input.rpm_limit, "RPM limit");
  if (!rpm.ok) {
    fieldErrors.rpm_limit = rpm.error;
  }

  const tpm = parseOptionalPositiveInt(input.tpm_limit, "TPM limit");
  if (!tpm.ok) {
    fieldErrors.tpm_limit = tpm.error;
  }

  let budgetMicroUSD: number | undefined;
  if (input.monthly_budget_usd.trim()) {
    const parsedBudget = parseUSDToMicroUSD(input.monthly_budget_usd);
    if (!parsedBudget.ok) {
      fieldErrors.monthly_budget_usd = parsedBudget.error;
    } else {
      budgetMicroUSD = parsedBudget.value;
    }
  }

  let piiPolicy: PIIPolicy | undefined;
  const rawPolicy = input.pii_policy.trim().toLowerCase();
  if (rawPolicy) {
    if (rawPolicy === "off" || rawPolicy === "block" || rawPolicy === "redact") {
      piiPolicy = rawPolicy;
    } else {
      fieldErrors.pii_policy = "PII policy must be off, block, or redact.";
    }
  }

  let expiresAt: string | undefined;
  const rawExp = input.expires_at.trim();
  if (rawExp) {
    const parsedMs = Date.parse(rawExp);
    if (!RFC3339_PATTERN.test(rawExp) || Number.isNaN(parsedMs) || parsedMs <= nowMs) {
      fieldErrors.expires_at = "Expiration must be a valid RFC3339 timestamp in the future.";
    } else {
      expiresAt = rawExp;
    }
  }

  if (Object.keys(fieldErrors).length > 0) {
    return { ok: false, fieldErrors };
  }

  const payload: CreateKeyPayload = {
    tenant_id: tenantId,
    name,
    allowed_models: dedupedModels,
  };
  if (rpm.ok && rpm.value !== undefined) payload.rpm_limit = rpm.value;
  if (tpm.ok && tpm.value !== undefined) payload.tpm_limit = tpm.value;
  if (budgetMicroUSD !== undefined) payload.monthly_budget_micro_usd = budgetMicroUSD;
  if (piiPolicy !== undefined) payload.pii_policy = piiPolicy;
  if (expiresAt !== undefined) payload.expires_at = expiresAt;

  return { ok: true, payload };
}
