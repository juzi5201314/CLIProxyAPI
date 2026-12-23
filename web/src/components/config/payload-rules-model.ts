import {
  createDraftId,
  createEmptyModelRule,
  createEmptyStringRow,
  parseModelRulesFromWire,
  serializeModelRulesToWire,
  validateModelRuleDrafts,
  type ConfigDoc,
  type PayloadModelRuleDraft,
  type PayloadStringRowDraft,
} from "@/components/config/payload-replace-model";

export type PayloadParamValueKind = "string" | "number" | "boolean" | "null" | "json";

export interface PayloadParamRowDraft {
  id: string;
  path: string;
  kind: PayloadParamValueKind;
  text: string;
}

export interface PayloadRawParamRowDraft {
  id: string;
  path: string;
  raw: string;
}

export interface PayloadParamsRuleDraft {
  id: string;
  models: PayloadModelRuleDraft[];
  params: PayloadParamRowDraft[];
}

export interface PayloadRawRuleDraft {
  id: string;
  models: PayloadModelRuleDraft[];
  params: PayloadRawParamRowDraft[];
}

export interface PayloadFilterRuleDraft {
  id: string;
  models: PayloadModelRuleDraft[];
  paths: PayloadStringRowDraft[];
}

export type PayloadRuleValidationCode =
  | "models_empty"
  | "model_name_empty"
  | "match_invalid_number"
  | "match_invalid_json"
  | "params_empty"
  | "param_path_blank"
  | "param_number_invalid"
  | "param_json_invalid"
  | "raw_value_empty"
  | "raw_value_invalid_json"
  | "filter_paths_empty"
  | "filter_path_blank";

export interface PayloadRuleValidationIssue {
  ruleIndex: number;
  code: PayloadRuleValidationCode;
  itemIndex?: number;
  field?: "match" | "not-match";
}

function isPlainObject(value: unknown): value is ConfigDoc {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function cloneModelRule(model: PayloadModelRuleDraft): PayloadModelRuleDraft {
  return {
    ...model,
    id: createDraftId("model"),
    headers: model.headers.map((h) => ({ ...h, id: createDraftId("hdr") })),
    match: model.match.map((r) => ({ ...r, id: createDraftId("match") })),
    notMatch: model.notMatch.map((r) => ({ ...r, id: createDraftId("match") })),
    exist: model.exist.map((r) => ({ ...r, id: createDraftId("str") })),
    notExist: model.notExist.map((r) => ({ ...r, id: createDraftId("str") })),
  };
}

function cloneModelRules(models: PayloadModelRuleDraft[]): PayloadModelRuleDraft[] {
  return models.map(cloneModelRule);
}

export function createEmptyParamRow(
  path = "",
  kind: PayloadParamValueKind = "string",
  text = "",
): PayloadParamRowDraft {
  return {
    id: createDraftId("param"),
    path,
    kind,
    text,
  };
}

export function createEmptyRawParamRow(path = "", raw = ""): PayloadRawParamRowDraft {
  return {
    id: createDraftId("param"),
    path,
    raw,
  };
}

export function createDefaultParamsRule(): PayloadParamsRuleDraft {
  return {
    id: createDraftId("rule"),
    models: [createEmptyModelRule("*")],
    params: [createEmptyParamRow()],
  };
}

export function createDefaultRawRule(): PayloadRawRuleDraft {
  return {
    id: createDraftId("rule"),
    models: [createEmptyModelRule("*")],
    params: [createEmptyRawParamRow()],
  };
}

export function createDefaultFilterRule(): PayloadFilterRuleDraft {
  return {
    id: createDraftId("rule"),
    models: [createEmptyModelRule("*")],
    paths: [createEmptyStringRow("")],
  };
}

export function clonePayloadParamsRule(rule: PayloadParamsRuleDraft): PayloadParamsRuleDraft {
  return {
    id: createDraftId("rule"),
    models: cloneModelRules(rule.models),
    params: rule.params.map((row) => ({ ...row, id: createDraftId("param") })),
  };
}

export function clonePayloadRawRule(rule: PayloadRawRuleDraft): PayloadRawRuleDraft {
  return {
    id: createDraftId("rule"),
    models: cloneModelRules(rule.models),
    params: rule.params.map((row) => ({ ...row, id: createDraftId("param") })),
  };
}

export function clonePayloadFilterRule(rule: PayloadFilterRuleDraft): PayloadFilterRuleDraft {
  return {
    id: createDraftId("rule"),
    models: cloneModelRules(rule.models),
    paths: rule.paths.map((row) => ({ ...row, id: createDraftId("str") })),
  };
}

function parseParamRow(path: string, value: unknown): PayloadParamRowDraft {
  if (typeof value === "string") {
    return { id: createDraftId("param"), path, kind: "string", text: value };
  }
  if (typeof value === "number") {
    return { id: createDraftId("param"), path, kind: "number", text: String(value) };
  }
  if (typeof value === "boolean") {
    return { id: createDraftId("param"), path, kind: "boolean", text: value ? "true" : "false" };
  }
  if (value === null || value === undefined) {
    return { id: createDraftId("param"), path, kind: "null", text: "" };
  }
  return { id: createDraftId("param"), path, kind: "json", text: JSON.stringify(value) ?? "" };
}

function parseRawParamRow(path: string, value: unknown): PayloadRawParamRowDraft {
  const raw =
    typeof value === "string"
      ? value
      : value === undefined
        ? ""
        : (JSON.stringify(value) ?? "");
  return { id: createDraftId("param"), path, raw };
}

function parseParamsRuleFromWire(raw: unknown): PayloadParamsRuleDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const paramsRaw = isPlainObject(obj.params) ? obj.params : {};
  return {
    id: createDraftId("rule"),
    models: parseModelRulesFromWire(obj.models),
    params: Object.entries(paramsRaw).map(([path, value]) => parseParamRow(path, value)),
  };
}

function parseRawRuleFromWire(raw: unknown): PayloadRawRuleDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const paramsRaw = isPlainObject(obj.params) ? obj.params : {};
  return {
    id: createDraftId("rule"),
    models: parseModelRulesFromWire(obj.models),
    params: Object.entries(paramsRaw).map(([path, value]) => parseRawParamRow(path, value)),
  };
}

function parseFilterRuleFromWire(raw: unknown): PayloadFilterRuleDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const rawParams = Array.isArray(obj.params) ? obj.params : [];
  return {
    id: createDraftId("rule"),
    models: parseModelRulesFromWire(obj.models),
    paths: rawParams.map((item) =>
      createEmptyStringRow(item === null || item === undefined ? "" : String(item)),
    ),
  };
}

export function parsePayloadParamsRules(raw: unknown): PayloadParamsRuleDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map(parseParamsRuleFromWire);
}

export function parsePayloadRawRules(raw: unknown): PayloadRawRuleDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map(parseRawRuleFromWire);
}

export function parsePayloadFilterRules(raw: unknown): PayloadFilterRuleDraft[] {
  if (!Array.isArray(raw)) return [];
  return raw.map(parseFilterRuleFromWire);
}

export function serializePayloadParamValue(row: PayloadParamRowDraft): { ok: boolean; value: unknown } {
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

export function isPayloadParamValueInvalid(row: PayloadParamRowDraft): boolean {
  if (row.kind !== "number" && row.kind !== "json") return false;
  return !serializePayloadParamValue(row).ok;
}

export function serializePayloadParamsRules(rules: PayloadParamsRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => {
    const params: ConfigDoc = {};
    for (const row of rule.params) {
      const path = row.path.trim();
      if (!path) continue;
      const serialized = serializePayloadParamValue(row);
      params[path] = serialized.ok ? serialized.value : row.text;
    }
    return {
      models: serializeModelRulesToWire(rule.models),
      params,
    };
  });
}

export function serializePayloadRawRules(rules: PayloadRawRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => {
    const params: ConfigDoc = {};
    for (const row of rule.params) {
      const path = row.path.trim();
      if (!path) continue;
      params[path] = row.raw;
    }
    return {
      models: serializeModelRulesToWire(rule.models),
      params,
    };
  });
}

export function serializePayloadFilterRules(rules: PayloadFilterRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => ({
    models: serializeModelRulesToWire(rule.models),
    params: rule.paths.map((row) => row.value.trim()).filter(Boolean),
  }));
}

function appendModelIssues(
  issues: PayloadRuleValidationIssue[],
  models: PayloadModelRuleDraft[],
  ruleIndex: number,
): void {
  for (const issue of validateModelRuleDrafts(models)) {
    issues.push({ ruleIndex, code: issue.code, itemIndex: issue.itemIndex, field: issue.field });
  }
}

export function validatePayloadParamsRulesDrafts(
  rules: PayloadParamsRuleDraft[],
): PayloadRuleValidationIssue[] {
  const issues: PayloadRuleValidationIssue[] = [];
  rules.forEach((rule, ruleIndex) => {
    appendModelIssues(issues, rule.models, ruleIndex);
    if (rule.params.length === 0) {
      issues.push({ ruleIndex, code: "params_empty" });
      return;
    }
    rule.params.forEach((row, rowIndex) => {
      if (row.path.trim() === "") {
        issues.push({ ruleIndex, code: "param_path_blank", itemIndex: rowIndex });
        return;
      }
      if (isPayloadParamValueInvalid(row)) {
        issues.push({
          ruleIndex,
          code: row.kind === "number" ? "param_number_invalid" : "param_json_invalid",
          itemIndex: rowIndex,
        });
      }
    });
  });
  return issues;
}

function isRawJSONValid(raw: string): boolean {
  const trimmed = raw.trim();
  if (trimmed === "") return false;
  try {
    JSON.parse(trimmed);
    return true;
  } catch {
    return false;
  }
}

export function isPayloadRawValueInvalid(row: PayloadRawParamRowDraft): boolean {
  if (row.path.trim() === "") return false;
  return row.raw.trim() === "" || !isRawJSONValid(row.raw);
}

export function validatePayloadRawRulesDrafts(rules: PayloadRawRuleDraft[]): PayloadRuleValidationIssue[] {
  const issues: PayloadRuleValidationIssue[] = [];
  rules.forEach((rule, ruleIndex) => {
    appendModelIssues(issues, rule.models, ruleIndex);
    if (rule.params.length === 0) {
      issues.push({ ruleIndex, code: "params_empty" });
      return;
    }
    rule.params.forEach((row, rowIndex) => {
      if (row.path.trim() === "") {
        issues.push({ ruleIndex, code: "param_path_blank", itemIndex: rowIndex });
        return;
      }
      if (row.raw.trim() === "") {
        issues.push({ ruleIndex, code: "raw_value_empty", itemIndex: rowIndex });
        return;
      }
      if (!isRawJSONValid(row.raw)) {
        issues.push({ ruleIndex, code: "raw_value_invalid_json", itemIndex: rowIndex });
      }
    });
  });
  return issues;
}

export function validatePayloadFilterRulesDrafts(
  rules: PayloadFilterRuleDraft[],
): PayloadRuleValidationIssue[] {
  const issues: PayloadRuleValidationIssue[] = [];
  rules.forEach((rule, ruleIndex) => {
    appendModelIssues(issues, rule.models, ruleIndex);
    if (rule.paths.length === 0) {
      issues.push({ ruleIndex, code: "filter_paths_empty" });
      return;
    }
    rule.paths.forEach((row, rowIndex) => {
      if (row.value.trim() === "") {
        issues.push({ ruleIndex, code: "filter_path_blank", itemIndex: rowIndex });
      }
    });
  });
  return issues;
}
