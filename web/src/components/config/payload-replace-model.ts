export type ConfigDoc = Record<string, unknown>;

export const PAYLOAD_PROTOCOLS = [
  "openai",
  "openai-response",
  "claude",
  "codex",
  "gemini",
  "antigravity",
  "meta",
  "interactions",
] as const;

export const PAYLOAD_FROM_PROTOCOLS = [
  "openai",
  "responses",
  "claude",
  "gemini",
] as const;

export const PAYLOAD_REPLACE_ROLES = ["system", "developer", "user"] as const;
export type PayloadReplaceRole = (typeof PAYLOAD_REPLACE_ROLES)[number];

export type MatchValueKind = "string" | "number" | "boolean" | "null" | "json";

export interface PayloadHeaderRowDraft {
  id: string;
  key: string;
  value: string;
}

export interface PayloadMatchRowDraft {
  id: string;
  path: string;
  kind: MatchValueKind;
  text: string;
}

export interface PayloadStringRowDraft {
  id: string;
  value: string;
}

export interface PayloadModelRuleDraft {
  id: string;
  name: string;
  provider: string;
  protocol: string;
  fromProtocol: string;
  headers: PayloadHeaderRowDraft[];
  match: PayloadMatchRowDraft[];
  notMatch: PayloadMatchRowDraft[];
  exist: PayloadStringRowDraft[];
  notExist: PayloadStringRowDraft[];
}

export interface PayloadReplaceTargetDraft {
  mode: "role" | "paths";
  role: string;
  scope: "all" | "positions";
  positionsText: string;
  paths: PayloadStringRowDraft[];
  conflictPathsRole?: boolean;
  conflictAllPositions?: boolean;
}

export interface PayloadReplacementDraft {
  id: string;
  kind: "literal" | "regex" | "invalid";
  source: string;
  replacement: string;
  raw?: unknown;
}

export interface PayloadReplaceRuleDraft {
  id: string;
  models: PayloadModelRuleDraft[];
  target: PayloadReplaceTargetDraft;
  replacements: PayloadReplacementDraft[];
}

export type PayloadModelValidationCode =
  | "models_empty"
  | "model_name_empty"
  | "match_invalid_number"
  | "match_invalid_json";

export interface PayloadModelValidationIssue {
  code: PayloadModelValidationCode;
  itemIndex?: number;
  field?: "match" | "not-match";
}

export interface PayloadReplaceValidationIssue {
  ruleIndex: number;
  code:
    | PayloadModelValidationCode
    | "target_paths_empty"
    | "target_path_blank"
    | "target_conflict_paths_role"
    | "target_role_invalid"
    | "target_conflict_all_positions"
    | "target_positions_empty"
    | "target_positions_invalid"
    | "replacements_empty"
    | "replacement_invalid_shape"
    | "replacement_literal_source_empty"
    | "replacement_regex_pattern_empty";
  itemIndex?: number;
  field?: "match" | "not-match";
}

let nextDraftId = 1;

export function createDraftId(prefix = "pr"): string {
  nextDraftId += 1;
  return `${prefix}-${nextDraftId}`;
}

function isPlainObject(value: unknown): value is ConfigDoc {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function createEmptyModelRule(name = "*"): PayloadModelRuleDraft {
  return {
    id: createDraftId("model"),
    name,
    provider: "",
    protocol: "",
    fromProtocol: "",
    headers: [],
    match: [],
    notMatch: [],
    exist: [],
    notExist: [],
  };
}

export function createEmptyReplacement(kind: "literal" | "regex" = "literal"): PayloadReplacementDraft {
  return {
    id: createDraftId("repl"),
    kind,
    source: "",
    replacement: "",
  };
}

export function createEmptyStringRow(value = ""): PayloadStringRowDraft {
  return {
    id: createDraftId("str"),
    value,
  };
}

export function createEmptyHeaderRow(): PayloadHeaderRowDraft {
  return {
    id: createDraftId("hdr"),
    key: "",
    value: "",
  };
}

export function createEmptyMatchRow(): PayloadMatchRowDraft {
  return {
    id: createDraftId("match"),
    path: "",
    kind: "string",
    text: "",
  };
}

export function createDefaultReplaceRule(): PayloadReplaceRuleDraft {
  return {
    id: createDraftId("rule"),
    models: [createEmptyModelRule("*")],
    target: {
      mode: "role",
      role: "user",
      scope: "all",
      positionsText: "1",
      paths: [createEmptyStringRow("")],
    },
    replacements: [createEmptyReplacement("literal")],
  };
}

export function cloneReplaceRuleDraft(rule: PayloadReplaceRuleDraft): PayloadReplaceRuleDraft {
  return {
    id: createDraftId("rule"),
    models: rule.models.map((m) => ({
      ...m,
      id: createDraftId("model"),
      headers: m.headers.map((h) => ({ ...h, id: createDraftId("hdr") })),
      match: m.match.map((r) => ({ ...r, id: createDraftId("match") })),
      notMatch: m.notMatch.map((r) => ({ ...r, id: createDraftId("match") })),
      exist: m.exist.map((r) => ({ ...r, id: createDraftId("str") })),
      notExist: m.notExist.map((r) => ({ ...r, id: createDraftId("str") })),
    })),
    target: {
      ...rule.target,
      paths: rule.target.paths.map((p) => ({ ...p, id: createDraftId("str") })),
    },
    replacements: rule.replacements.map((r) => ({
      ...r,
      id: createDraftId("repl"),
    })),
  };
}

function parseMatchRowsFromWire(raw: unknown): PayloadMatchRowDraft[] {
  if (!Array.isArray(raw)) return [];
  const rows: PayloadMatchRowDraft[] = [];
  for (const entry of raw) {
    if (!isPlainObject(entry)) continue;
    for (const [path, value] of Object.entries(entry)) {
      if (typeof value === "string") {
        rows.push({ id: createDraftId("match"), path, kind: "string", text: value });
      } else if (typeof value === "number") {
        rows.push({ id: createDraftId("match"), path, kind: "number", text: String(value) });
      } else if (typeof value === "boolean") {
        rows.push({ id: createDraftId("match"), path, kind: "boolean", text: value ? "true" : "false" });
      } else if (value === null) {
        rows.push({ id: createDraftId("match"), path, kind: "null", text: "" });
      } else {
        rows.push({ id: createDraftId("match"), path, kind: "json", text: JSON.stringify(value) });
      }
    }
  }
  return rows;
}

function parseStringRowsFromWire(raw: unknown): PayloadStringRowDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map((item) => ({
    id: createDraftId("str"),
    value: item === null || item === undefined ? "" : String(item),
  }));
}

export function parseModelRuleFromWire(raw: unknown): PayloadModelRuleDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const headersRaw = isPlainObject(obj.headers) ? obj.headers : {};
  const headers: PayloadHeaderRowDraft[] = Object.entries(headersRaw).map(([key, val]) => ({
    id: createDraftId("hdr"),
    key,
    value: val === null || val === undefined ? "" : String(val),
  }));
  return {
    id: createDraftId("model"),
    name: typeof obj.name === "string" ? obj.name : "",
    provider: typeof obj.provider === "string" ? obj.provider : "",
    protocol: typeof obj.protocol === "string" ? obj.protocol : "",
    fromProtocol: typeof obj["from-protocol"] === "string" ? obj["from-protocol"] : "",
    headers,
    match: parseMatchRowsFromWire(obj.match),
    notMatch: parseMatchRowsFromWire(obj["not-match"]),
    exist: parseStringRowsFromWire(obj.exist),
    notExist: parseStringRowsFromWire(obj["not-exist"]),
  };
}

export function parseModelRulesFromWire(raw: unknown): PayloadModelRuleDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map(parseModelRuleFromWire);
}

function parseTargetFromWire(raw: unknown): PayloadReplaceTargetDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const hasPaths = Array.isArray(obj.paths);
  const rawPositions = Array.isArray(obj.positions) ? obj.positions : [];
  const positionsText = rawPositions.map((p) => (p === null || p === undefined ? "" : String(p))).join(", ");
  const hasAll = obj.all === true;

  if (hasPaths) {
    const paths = (obj.paths as unknown[]).map((item) => ({
      id: createDraftId("str"),
      value: item === null || item === undefined ? "" : String(item),
    }));
    const conflictPathsRole =
      (typeof obj.role === "string" && obj.role !== "") || hasAll || rawPositions.length > 0;
    return {
      mode: "paths",
      role: typeof obj.role === "string" && obj.role ? obj.role : "user",
      scope: hasAll ? "all" : "positions",
      positionsText: positionsText || "1",
      paths,
      conflictPathsRole: conflictPathsRole || undefined,
    };
  }

  return {
    mode: "role",
    role: typeof obj.role === "string" ? obj.role : "",
    scope: hasAll && rawPositions.length === 0 ? "all" : rawPositions.length > 0 ? "positions" : hasAll ? "all" : "positions",
    positionsText,
    paths: [createEmptyStringRow("")],
    conflictAllPositions: hasAll && rawPositions.length > 0 ? true : undefined,
  };
}

function parseReplacementFromWire(raw: unknown): PayloadReplacementDraft {
  if (!isPlainObject(raw)) {
    return {
      id: createDraftId("repl"),
      kind: "invalid",
      source: "",
      replacement: "",
      raw,
    };
  }
  const entries = Object.entries(raw);
  if (entries.length === 1) {
    const first = entries[0];
    if (first && typeof first[1] === "string") {
      return {
        id: createDraftId("repl"),
        kind: "literal",
        source: first[0],
        replacement: first[1],
      };
    }
  }
  if (entries.length === 2 && "pattern" in raw && "replacement" in raw) {
    if (typeof raw.pattern === "string" && typeof raw.replacement === "string") {
      return {
        id: createDraftId("repl"),
        kind: "regex",
        source: raw.pattern,
        replacement: raw.replacement,
      };
    }
  }
  return {
    id: createDraftId("repl"),
    kind: "invalid",
    source: "",
    replacement: "",
    raw,
  };
}

export function parsePayloadReplaceRules(raw: unknown): PayloadReplaceRuleDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map((item) => {
    const obj = isPlainObject(item) ? item : {};
    const models = parseModelRulesFromWire(obj.models);
    const replacements = Array.isArray(obj.replacements) ? obj.replacements.map(parseReplacementFromWire) : [];
    return {
      id: createDraftId("rule"),
      models,
      target: parseTargetFromWire(obj.target),
      replacements,
    };
  });
}

/** Parse comma/whitespace-separated one-based positions while keeping invalid tokens detectable. */
export function parsePositionsText(text: string): {
  values: unknown[];
  validNumbers: number[];
  hasInvalid: boolean;
} {
  const tokens = text
    .split(/[\s,，]+/)
    .map((t) => t.trim())
    .filter(Boolean);
  const values: unknown[] = [];
  const validNumbers: number[] = [];
  let hasInvalid = false;

  for (const token of tokens) {
    if (/^[1-9]\d*$/.test(token)) {
      const n = Number(token);
      if (Number.isSafeInteger(n) && n >= 1) {
        values.push(n);
        validNumbers.push(n);
        continue;
      }
    }
    hasInvalid = true;
    if (/^-?\d+$/.test(token)) {
      const n = Number(token);
      values.push(Number.isSafeInteger(n) ? n : token);
    } else {
      values.push(token);
    }
  }

  return { values, validNumbers, hasInvalid };
}

export function serializeMatchRowValue(row: PayloadMatchRowDraft): { ok: boolean; value: unknown } {
  switch (row.kind) {
    case "string":
      return { ok: true, value: row.text };
    case "boolean":
      return { ok: true, value: row.text === "true" };
    case "null":
      return { ok: true, value: null };
    case "number": {
      const trimmed = row.text.trim();
      if (trimmed === "") return { ok: false, value: 0 };
      const parsed = Number(trimmed);
      if (!Number.isFinite(parsed)) return { ok: false, value: 0 };
      return { ok: true, value: parsed };
    }
    case "json": {
      const trimmed = row.text.trim();
      if (trimmed === "") return { ok: false, value: null };
      try {
        return { ok: true, value: JSON.parse(trimmed) as unknown };
      } catch {
        return { ok: false, value: null };
      }
    }
  }
}

function serializeMatchRowsToWire(rows: PayloadMatchRowDraft[]): Record<string, unknown>[] | undefined {
  const out: Record<string, unknown>[] = [];
  for (const row of rows) {
    const path = row.path.trim();
    if (!path) continue;
    const serialized = serializeMatchRowValue(row);
    out.push({ [path]: serialized.ok ? serialized.value : row.text });
  }
  return out.length > 0 ? out : undefined;
}

export function serializeModelRuleToWire(model: PayloadModelRuleDraft): ConfigDoc {
  const out: ConfigDoc = {
    name: model.name.trim(),
  };
  const provider = model.provider.trim();
  if (provider) out.provider = provider;
  const protocol = model.protocol.trim();
  if (protocol) out.protocol = protocol;
  const fromProtocol = model.fromProtocol.trim();
  if (fromProtocol) out["from-protocol"] = fromProtocol;

  const headers: Record<string, string> = {};
  for (const row of model.headers) {
    const key = row.key.trim();
    if (key) headers[key] = row.value;
  }
  if (Object.keys(headers).length > 0) out.headers = headers;

  const match = serializeMatchRowsToWire(model.match);
  if (match) out.match = match;

  const notMatch = serializeMatchRowsToWire(model.notMatch);
  if (notMatch) out["not-match"] = notMatch;

  const exist = model.exist.map((r) => r.value.trim()).filter(Boolean);
  if (exist.length > 0) out.exist = exist;

  const notExist = model.notExist.map((r) => r.value.trim()).filter(Boolean);
  if (notExist.length > 0) out["not-exist"] = notExist;

  return out;
}

export function serializeModelRulesToWire(models: PayloadModelRuleDraft[]): ConfigDoc[] {
  return models.map(serializeModelRuleToWire);
}

function serializeTargetToWire(target: PayloadReplaceTargetDraft): ConfigDoc {
  if (target.mode === "paths") {
    return {
      paths: target.paths.map((p) => p.value),
    };
  }
  if (target.scope === "all") {
    return {
      role: target.role,
      all: true,
    };
  }
  const { values } = parsePositionsText(target.positionsText);
  return {
    role: target.role,
    positions: values,
  };
}

function serializeReplacementToWire(item: PayloadReplacementDraft): unknown {
  if (item.kind === "literal") {
    return { [item.source]: item.replacement };
  }
  if (item.kind === "regex") {
    return {
      pattern: item.source,
      replacement: item.replacement,
    };
  }
  return item.raw ?? {};
}

export function serializePayloadReplaceRules(rules: PayloadReplaceRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => ({
    models: rule.models.map(serializeModelRuleToWire),
    target: serializeTargetToWire(rule.target),
    replacements: rule.replacements.map(serializeReplacementToWire),
  }));
}

export function countModelAdvancedConditions(model: PayloadModelRuleDraft): number {
  return (
    model.headers.filter((h) => h.key.trim() !== "").length +
    model.match.filter((m) => m.path.trim() !== "").length +
    model.notMatch.filter((m) => m.path.trim() !== "").length +
    model.exist.filter((e) => e.value.trim() !== "").length +
    model.notExist.filter((e) => e.value.trim() !== "").length
  );
}

export function validateModelRuleDrafts(models: PayloadModelRuleDraft[]): PayloadModelValidationIssue[] {
  const issues: PayloadModelValidationIssue[] = [];
  if (models.length === 0) {
    issues.push({ code: "models_empty" });
    return issues;
  }
  models.forEach((model, modelIndex) => {
    if (model.name.trim() === "") {
      issues.push({ code: "model_name_empty", itemIndex: modelIndex });
    }
    const checkMatchRows = (rows: PayloadMatchRowDraft[], field: "match" | "not-match") => {
      rows.forEach((row, rowIndex) => {
        if (row.path.trim() === "") return;
        const res = serializeMatchRowValue(row);
        if (!res.ok) {
          issues.push({
            code: row.kind === "number" ? "match_invalid_number" : "match_invalid_json",
            itemIndex: rowIndex,
            field,
          });
        }
      });
    };
    checkMatchRows(model.match, "match");
    checkMatchRows(model.notMatch, "not-match");
  });
  return issues;
}

/** Validate editor drafts (catches both wire-level violations and unparseable draft inputs). */
export function validatePayloadReplaceDrafts(rules: PayloadReplaceRuleDraft[]): PayloadReplaceValidationIssue[] {
  const issues: PayloadReplaceValidationIssue[] = [];

  rules.forEach((rule, ruleIndex) => {
    for (const issue of validateModelRuleDrafts(rule.models)) {
      issues.push({ ruleIndex, code: issue.code, itemIndex: issue.itemIndex, field: issue.field });
    }

    if (rule.target.mode === "paths") {
      if (rule.target.conflictPathsRole) {
        issues.push({ ruleIndex, code: "target_conflict_paths_role" });
      }
      if (rule.target.paths.length === 0) {
        issues.push({ ruleIndex, code: "target_paths_empty" });
      } else {
        rule.target.paths.forEach((p, pathIndex) => {
          if (p.value.trim() === "") {
            issues.push({ ruleIndex, code: "target_path_blank", itemIndex: pathIndex });
          }
        });
      }
    } else {
      if (rule.target.conflictAllPositions) {
        issues.push({ ruleIndex, code: "target_conflict_all_positions" });
      }
      if (!(PAYLOAD_REPLACE_ROLES as readonly string[]).includes(rule.target.role)) {
        issues.push({ ruleIndex, code: "target_role_invalid" });
      }
      if (rule.target.scope === "positions") {
        const parsed = parsePositionsText(rule.target.positionsText);
        if (parsed.values.length === 0) {
          issues.push({ ruleIndex, code: "target_positions_empty" });
        } else if (parsed.hasInvalid) {
          issues.push({ ruleIndex, code: "target_positions_invalid" });
        }
      }
    }

    if (rule.replacements.length === 0) {
      issues.push({ ruleIndex, code: "replacements_empty" });
    } else {
      rule.replacements.forEach((repl, replIndex) => {
        if (repl.kind === "invalid") {
          issues.push({ ruleIndex, code: "replacement_invalid_shape", itemIndex: replIndex });
        } else if (repl.kind === "literal" && repl.source === "") {
          issues.push({ ruleIndex, code: "replacement_literal_source_empty", itemIndex: replIndex });
        } else if (repl.kind === "regex" && repl.source === "") {
          issues.push({ ruleIndex, code: "replacement_regex_pattern_empty", itemIndex: replIndex });
        }
      });
    }
  });

  return issues;
}

/** Validate raw wire JSON for requests.payload.replace before sending PATCH/PUT to the server. */
export function validatePayloadReplaceWire(raw: unknown): PayloadReplaceValidationIssue[] {
  if (raw === undefined || raw === null) return [];
  if (!Array.isArray(raw)) {
    return [{ ruleIndex: 0, code: "replacements_empty" }];
  }

  const issues: PayloadReplaceValidationIssue[] = [];
  raw.forEach((item, ruleIndex) => {
    const rule = isPlainObject(item) ? item : {};

    const models = Array.isArray(rule.models) ? rule.models : [];
    if (models.length === 0) {
      issues.push({ ruleIndex, code: "models_empty" });
    } else {
      models.forEach((m, modelIndex) => {
        const modelObj = isPlainObject(m) ? m : {};
        if (typeof modelObj.name !== "string" || modelObj.name.trim() === "") {
          issues.push({ ruleIndex, code: "model_name_empty", itemIndex: modelIndex });
        }
      });
    }

    const target = isPlainObject(rule.target) ? rule.target : {};
    const hasPathsProp = "paths" in target && target.paths !== undefined && target.paths !== null;
    if (hasPathsProp) {
      const paths = Array.isArray(target.paths) ? target.paths : [];
      if (paths.length === 0) {
        issues.push({ ruleIndex, code: "target_paths_empty" });
      }
      const hasRoleConflict =
        (typeof target.role === "string" && target.role !== "") ||
        target.all === true ||
        (Array.isArray(target.positions) && target.positions.length > 0);
      if (hasRoleConflict) {
        issues.push({ ruleIndex, code: "target_conflict_paths_role" });
      }
      paths.forEach((p, pathIndex) => {
        if (typeof p !== "string" || p.trim() === "") {
          issues.push({ ruleIndex, code: "target_path_blank", itemIndex: pathIndex });
        }
      });
    } else {
      if (typeof target.role !== "string" || !(PAYLOAD_REPLACE_ROLES as readonly string[]).includes(target.role)) {
        issues.push({ ruleIndex, code: "target_role_invalid" });
      }
      const positions = Array.isArray(target.positions) ? target.positions : [];
      if (target.all === true) {
        if (positions.length > 0) {
          issues.push({ ruleIndex, code: "target_conflict_all_positions" });
        }
      } else if (positions.length === 0) {
        issues.push({ ruleIndex, code: "target_positions_empty" });
      }
      for (const pos of positions) {
        if (typeof pos !== "number" || !Number.isInteger(pos) || pos < 1) {
          issues.push({ ruleIndex, code: "target_positions_invalid" });
          break;
        }
      }
    }

    const replacements = Array.isArray(rule.replacements) ? rule.replacements : [];
    if (replacements.length === 0) {
      issues.push({ ruleIndex, code: "replacements_empty" });
    } else {
      replacements.forEach((r, replIndex) => {
        if (!isPlainObject(r)) {
          issues.push({ ruleIndex, code: "replacement_invalid_shape", itemIndex: replIndex });
          return;
        }
        const entries = Object.entries(r);
        if (entries.length === 1) {
          const first = entries[0];
          if (!first || typeof first[1] !== "string") {
            issues.push({ ruleIndex, code: "replacement_invalid_shape", itemIndex: replIndex });
          } else if (first[0] === "") {
            issues.push({ ruleIndex, code: "replacement_literal_source_empty", itemIndex: replIndex });
          }
          return;
        }
        if (entries.length === 2 && "pattern" in r && "replacement" in r) {
          if (typeof r.pattern !== "string" || typeof r.replacement !== "string") {
            issues.push({ ruleIndex, code: "replacement_invalid_shape", itemIndex: replIndex });
          } else if (r.pattern === "") {
            issues.push({ ruleIndex, code: "replacement_regex_pattern_empty", itemIndex: replIndex });
          }
          return;
        }
        issues.push({ ruleIndex, code: "replacement_invalid_shape", itemIndex: replIndex });
      });
    }
  });

  return issues;
}
