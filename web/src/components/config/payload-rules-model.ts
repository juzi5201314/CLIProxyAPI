import {
  createDraftId,
  createEmptyModelRule,
  createEmptyStringRow,
  parseModelRulesFromWire,
  parsePayloadValue,
  serializeModelRulesToWire,
  serializePayloadValue,
  validateModelRuleDrafts,
  type ConfigDoc,
  type PayloadMatchRowDraft,
  type PayloadModelRuleDraft,
  type PayloadReplaceRuleDraft,
  type PayloadReplaceValidationIssue,
  type PayloadStringRowDraft,
} from "./payload-replace-model.ts";

export type PayloadParamRowDraft = PayloadMatchRowDraft;
export type PayloadParamValueKind = PayloadParamRowDraft["kind"];

export interface PayloadRawParamRowDraft {
  id: string;
  path: string;
  raw: string;
  original?: unknown;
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
  | "param_path_duplicate"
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

function parseRawParamRow(path: string, value: unknown): PayloadRawParamRowDraft {
  const raw = typeof value === "string" ? value : JSON.stringify(value);
  return { id: createDraftId("param"), path, raw, original: value };
}

function parseParamsRuleFromWire(raw: unknown): PayloadParamsRuleDraft {
  const obj = isPlainObject(raw) ? raw : {};
  const paramsRaw = isPlainObject(obj.params) ? obj.params : {};
  return {
    id: createDraftId("rule"),
    models: parseModelRulesFromWire(obj.models),
    params: Object.entries(paramsRaw).map(([path, value]) => parsePayloadValue(path, value)),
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

export interface PayloadRuleEdit<T, I = PayloadRuleValidationIssue> {
  rules: T[];
  issues: I[];
  wire: ConfigDoc[] | undefined;
}

export interface PayloadEdits {
  override?: PayloadRuleEdit<PayloadParamsRuleDraft>;
  default?: PayloadRuleEdit<PayloadParamsRuleDraft>;
  "override-raw"?: PayloadRuleEdit<PayloadRawRuleDraft>;
  "default-raw"?: PayloadRuleEdit<PayloadRawRuleDraft>;
  filter?: PayloadRuleEdit<PayloadFilterRuleDraft>;
  replace?: PayloadRuleEdit<PayloadReplaceRuleDraft, PayloadReplaceValidationIssue>;
}

/** Keep invalid input in the typed draft, never in an expert-mode or server document. */
export function editPayloadRules<T, I>(
  rules: T[],
  validate: (rules: T[]) => I[],
  serialize: (rules: T[]) => ConfigDoc[] | undefined,
): PayloadRuleEdit<T, I> {
  const issues = validate(rules);
  return { rules, issues, wire: issues.length ? undefined : serialize(rules) };
}

export function isPayloadParamValueInvalid(row: PayloadParamRowDraft): boolean {
  if (row.kind !== "number" && row.kind !== "json") return false;
  return !serializePayloadValue(row).ok;
}

export function serializePayloadParamsRules(rules: PayloadParamsRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => {
    const params = Object.fromEntries(rule.params.map((row) => [row.path.trim(), serializePayloadValue(row).value]));
    return {
      models: serializeModelRulesToWire(rule.models),
      params,
    };
  });
}

export function serializePayloadRawRules(rules: PayloadRawRuleDraft[]): ConfigDoc[] | undefined {
  if (rules.length === 0) return undefined;
  return rules.map((rule) => {
    const params = Object.fromEntries(rule.params.map(({ path, raw, original }) => {
      // A YAML null skips the write; the JSON fragment "null" explicitly writes null.
      const unchanged = typeof original !== "string" && JSON.stringify(original) === raw;
      return [path.trim(), unchanged ? original : raw];
    }));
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
  rules: (PayloadParamsRuleDraft | PayloadRawRuleDraft)[],
): PayloadRuleValidationIssue[] {
  const issues: PayloadRuleValidationIssue[] = [];
  rules.forEach((rule, ruleIndex) => {
    appendModelIssues(issues, rule.models, ruleIndex);
    if (rule.params.length === 0) {
      issues.push({ ruleIndex, code: "params_empty" });
      return;
    }
    const paths = new Set<string>();
    rule.params.forEach((row, itemIndex) => {
      const path = row.path.trim();
      if (!path) {
        issues.push({ ruleIndex, code: "param_path_blank", itemIndex });
      } else if (paths.has(path)) {
        issues.push({ ruleIndex, code: "param_path_duplicate", itemIndex });
      } else if ("raw" in row) {
        if (isPayloadRawValueInvalid(row)) {
          const code = row.raw.trim() ? "raw_value_invalid_json" : "raw_value_empty";
          issues.push({ ruleIndex, code, itemIndex });
        }
      } else if (isPayloadParamValueInvalid(row)) {
        const code = row.kind === "number" ? "param_number_invalid" : "param_json_invalid";
        issues.push({ ruleIndex, code, itemIndex });
      }
      paths.add(path);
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
