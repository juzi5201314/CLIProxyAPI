import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { AlertCircle, ArrowDown, ArrowUp, ChevronRight, Copy, Plus, Replace, Trash2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { PayloadModelsEditor } from "@/components/config/payload-model-rules-editor";
import {
  PayloadReplaceEditor,
  formatPayloadReplaceIssue,
} from "@/components/config/payload-replace-editor";
import {
  validatePayloadReplaceWire,
  createEmptyStringRow,
  type ConfigDoc,
  type PayloadModelRuleDraft,
  type PayloadStringRowDraft,
} from "@/components/config/payload-replace-model";
import {
  clonePayloadFilterRule,
  clonePayloadParamsRule,
  clonePayloadRawRule,
  createDefaultFilterRule,
  createDefaultParamsRule,
  createDefaultRawRule,
  createEmptyParamRow,
  createEmptyRawParamRow,
  isPayloadParamValueInvalid,
  isPayloadRawValueInvalid,
  parsePayloadFilterRules,
  parsePayloadParamsRules,
  parsePayloadRawRules,
  serializePayloadFilterRules,
  serializePayloadParamsRules,
  serializePayloadRawRules,
  validatePayloadFilterRulesDrafts,
  validatePayloadParamsRulesDrafts,
  validatePayloadRawRulesDrafts,
  type PayloadFilterRuleDraft,
  type PayloadParamRowDraft,
  type PayloadParamValueKind,
  type PayloadParamsRuleDraft,
  type PayloadRawParamRowDraft,
  type PayloadRawRuleDraft,
  type PayloadRuleValidationIssue,
} from "@/components/config/payload-rules-model";

function isPlainObject(value: unknown): value is ConfigDoc {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

type PayloadPolicyTab = "override" | "default" | "filter" | "replace" | "raw";

const ERROR_KEYS = ["override", "default", "filter", "override-raw", "default-raw", "replace"] as const;

const POLICY_TABS: PayloadPolicyTab[] = ["override", "default", "filter", "replace", "raw"];

export function formatPayloadRuleIssue(
  t: TFunction,
  issue: PayloadRuleValidationIssue,
  section: string,
): string {
  const detail = t(`config.payloadRules.errors.${issue.code}`, {
    item: issue.itemIndex !== undefined ? issue.itemIndex + 1 : undefined,
    field: issue.field,
  });
  return t("config.payloadRules.errors.rulePrefix", {
    section,
    rule: issue.ruleIndex + 1,
    message: detail,
  });
}

function formatIssueDetail(t: TFunction, issue: PayloadRuleValidationIssue): string {
  return t(`config.payloadRules.errors.${issue.code}`, {
    item: issue.itemIndex !== undefined ? issue.itemIndex + 1 : undefined,
    field: issue.field,
  });
}

/** Validate the persisted payload object before sending PATCH/PUT to the server. */
export function validatePayloadConfigWire(t: TFunction, rawPayload: unknown): string | null {
  if (!isPlainObject(rawPayload)) return null;

  const groups: Array<{ key: string; kind: "params" | "raw" | "filter" }> = [
    { key: "override", kind: "params" },
    { key: "default", kind: "params" },
    { key: "override-raw", kind: "raw" },
    { key: "default-raw", kind: "raw" },
    { key: "filter", kind: "filter" },
  ];

  for (const group of groups) {
    const raw = rawPayload[group.key];
    if (raw === undefined || raw === null) continue;
    if (!Array.isArray(raw)) {
      return t("config.payloadRules.errors.rule_invalid_shape", { section: group.key });
    }
    if (group.kind === "filter") {
      const issue = validatePayloadFilterRulesDrafts(parsePayloadFilterRules(raw))[0];
      if (issue) return formatPayloadRuleIssue(t, issue, group.key);
    } else if (group.kind === "raw") {
      const issue = validatePayloadRawRulesDrafts(parsePayloadRawRules(raw))[0];
      if (issue) return formatPayloadRuleIssue(t, issue, group.key);
    } else {
      const issue = validatePayloadParamsRulesDrafts(parsePayloadParamsRules(raw))[0];
      if (issue) return formatPayloadRuleIssue(t, issue, group.key);
    }
  }

  const replaceIssue = validatePayloadReplaceWire(rawPayload.replace)[0];
  if (replaceIssue) return formatPayloadReplaceIssue(t, replaceIssue);
  return null;
}

// ---------------------------------------------------------------- Top-level editor

export function PayloadConfigEditor({
  value,
  onChange,
  onValidationChange,
}: {
  value: unknown;
  onChange: (next: ConfigDoc) => void;
  onValidationChange?: (firstError: string | null) => void;
}) {
  const { t } = useTranslation();
  const payload = useMemo<ConfigDoc>(() => (isPlainObject(value) ? value : {}), [value]);
  const [policy, setPolicy] = useState<PayloadPolicyTab>("override");
  const [errors, setErrors] = useState<Record<string, string | null>>({});

  const reportError = useCallback((key: string, error: string | null) => {
    setErrors((prev) => (prev[key] === error ? prev : { ...prev, [key]: error }));
  }, []);

  const reportOverride = useCallback((error: string | null) => reportError("override", error), [reportError]);
  const reportDefault = useCallback((error: string | null) => reportError("default", error), [reportError]);
  const reportFilter = useCallback((error: string | null) => reportError("filter", error), [reportError]);
  const reportReplace = useCallback((error: string | null) => reportError("replace", error), [reportError]);
  const reportOverrideRaw = useCallback(
    (error: string | null) => reportError("override-raw", error),
    [reportError],
  );
  const reportDefaultRaw = useCallback(
    (error: string | null) => reportError("default-raw", error),
    [reportError],
  );

  const updateKey = useCallback(
    (key: string, next: ConfigDoc[] | undefined) => {
      const copy: ConfigDoc = { ...payload };
      if (next === undefined) {
        delete copy[key];
      } else {
        copy[key] = next;
      }
      onChange(copy);
    },
    [payload, onChange],
  );
  const firstError = ERROR_KEYS.map((key) => errors[key]).find((value) => Boolean(value)) ?? null;

  const onValidationChangeRef = useRef(onValidationChange);
  useEffect(() => {
    onValidationChangeRef.current = onValidationChange;
  }, [onValidationChange]);

  useEffect(() => {
    onValidationChangeRef.current?.(firstError);
  }, [firstError]);

  const countOf = (key: string): number => {
    const raw = payload[key];
    return Array.isArray(raw) ? raw.length : 0;
  };

  const counts: Record<PayloadPolicyTab, number> = {
    override: countOf("override"),
    default: countOf("default"),
    filter: countOf("filter"),
    replace: countOf("replace"),
    raw: countOf("override-raw") + countOf("default-raw"),
  };

  const tabHasError = (tab: PayloadPolicyTab): boolean => {
    if (tab === "raw") {
      return Boolean(errors["override-raw"] || errors["default-raw"]);
    }
    return Boolean(errors[tab]);
  };

  return (
    <div className="space-y-4">
      <div>
        <h4 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wider text-slate-400">
          <Replace className="size-3.5 text-indigo-500" />
          <span>{t("config.payloadRules.title")}</span>
        </h4>
        <p className="mt-1 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.hint")}
        </p>
        <p className="mt-1 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.orderHint")}
        </p>
      </div>

      <div className="flex flex-wrap gap-1.5">
        {POLICY_TABS.map((tab) => (
          <button
            key={tab}
            type="button"
            onClick={() => setPolicy(tab)}
            className={cn(
              "inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[11px] font-medium transition-colors",
              policy === tab
                ? "border-primary bg-primary text-primary-foreground shadow-2xs"
                : "border-border/60 bg-card/70 text-foreground/75 hover:bg-card hover:text-foreground",
            )}
          >
            <span>{t(`config.payloadRules.policies.${tab}.label`)}</span>
            <Badge
              variant="outline"
              className={cn(
                "h-4 min-w-4 px-1 font-mono text-[10px] font-normal",
                policy === tab && "border-primary-foreground/40 text-primary-foreground",
              )}
            >
              {counts[tab]}
            </Badge>
            {tabHasError(tab) ? <AlertCircle className="size-3 text-rose-500" /> : null}
          </button>
        ))}
      </div>

      {/* Keep every panel mounted so per-rule drafts and validation survive tab switches. */}
      <div className={cn(policy === "override" ? "block" : "hidden")}>
        <p className="mb-2 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.policies.override.hint")}
        </p>
        <RuleCollectionEditor<PayloadParamsRuleDraft>
          section="override"
          value={payload.override}
          parse={parsePayloadParamsRules}
          serialize={serializePayloadParamsRules}
          validate={validatePayloadParamsRulesDrafts}
          createRule={createDefaultParamsRule}
          cloneRule={clonePayloadParamsRule}
          onChange={(next) => updateKey("override", next)}
          onValidationChange={reportOverride}
          emptyHint={t("config.payloadRules.emptyHints.override")}
          renderCard={(rule, ctx) => <PayloadParamsRuleCard rule={rule} ctx={ctx} />}
        />
      </div>

      <div className={cn(policy === "default" ? "block" : "hidden")}>
        <p className="mb-2 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.policies.default.hint")}
        </p>
        <RuleCollectionEditor<PayloadParamsRuleDraft>
          section="default"
          value={payload.default}
          parse={parsePayloadParamsRules}
          serialize={serializePayloadParamsRules}
          validate={validatePayloadParamsRulesDrafts}
          createRule={createDefaultParamsRule}
          cloneRule={clonePayloadParamsRule}
          onChange={(next) => updateKey("default", next)}
          onValidationChange={reportDefault}
          emptyHint={t("config.payloadRules.emptyHints.default")}
          renderCard={(rule, ctx) => <PayloadParamsRuleCard rule={rule} ctx={ctx} />}
        />
      </div>

      <div className={cn(policy === "filter" ? "block" : "hidden")}>
        <p className="mb-2 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.policies.filter.hint")}
        </p>
        <RuleCollectionEditor<PayloadFilterRuleDraft>
          section="filter"
          value={payload.filter}
          parse={parsePayloadFilterRules}
          serialize={serializePayloadFilterRules}
          validate={validatePayloadFilterRulesDrafts}
          createRule={createDefaultFilterRule}
          cloneRule={clonePayloadFilterRule}
          onChange={(next) => updateKey("filter", next)}
          onValidationChange={reportFilter}
          emptyHint={t("config.payloadRules.emptyHints.filter")}
          renderCard={(rule, ctx) => <PayloadFilterRuleCard rule={rule} ctx={ctx} />}
        />
      </div>

      <div className={cn(policy === "replace" ? "block" : "hidden")}>
        <p className="mb-2 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.policies.replace.hint")}
        </p>
        <PayloadReplaceEditor
          value={payload.replace}
          onChange={(next) => updateKey("replace", next)}
          onValidationChange={reportReplace}
        />
      </div>

      <div className={cn(policy === "raw" ? "block" : "hidden")}>
        <p className="mb-3 text-[11px] leading-relaxed text-slate-400">
          {t("config.payloadRules.policies.raw.hint")}
        </p>
        <div className="space-y-5">
          <div className="space-y-2.5">
            <div>
              <h5 className="text-xs font-medium text-slate-700 dark:text-slate-300">
                {t("config.payloadRules.rawOverrideTitle")}
              </h5>
              <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
                {t("config.payloadRules.rawOverrideHint")}
              </p>
            </div>
            <RuleCollectionEditor<PayloadRawRuleDraft>
              section="override-raw"
              value={payload["override-raw"]}
              parse={parsePayloadRawRules}
              serialize={serializePayloadRawRules}
              validate={validatePayloadRawRulesDrafts}
              createRule={createDefaultRawRule}
              cloneRule={clonePayloadRawRule}
              onChange={(next) => updateKey("override-raw", next)}
              onValidationChange={reportOverrideRaw}
              emptyHint={t("config.payloadRules.emptyHints.overrideRaw")}
              renderCard={(rule, ctx) => <PayloadRawRuleCard rule={rule} ctx={ctx} />}
            />
          </div>
          <div className="space-y-2.5 border-t border-slate-200/70 pt-4 dark:border-slate-800">
            <div>
              <h5 className="text-xs font-medium text-slate-700 dark:text-slate-300">
                {t("config.payloadRules.rawDefaultTitle")}
              </h5>
              <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
                {t("config.payloadRules.rawDefaultHint")}
              </p>
            </div>
            <RuleCollectionEditor<PayloadRawRuleDraft>
              section="default-raw"
              value={payload["default-raw"]}
              parse={parsePayloadRawRules}
              serialize={serializePayloadRawRules}
              validate={validatePayloadRawRulesDrafts}
              createRule={createDefaultRawRule}
              cloneRule={clonePayloadRawRule}
              onChange={(next) => updateKey("default-raw", next)}
              onValidationChange={reportDefaultRaw}
              emptyHint={t("config.payloadRules.emptyHints.defaultRaw")}
              renderCard={(rule, ctx) => <PayloadRawRuleCard rule={rule} ctx={ctx} />}
            />
          </div>
        </div>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------- Rule collection

type RuleCollectionContext<T> = {
  index: number;
  total: number;
  expanded: boolean;
  issues: PayloadRuleValidationIssue[];
  onToggle: () => void;
  onChange: (next: T) => void;
  onMoveUp: () => void;
  onMoveDown: () => void;
  onDuplicate: () => void;
  onDelete: () => void;
};

function RuleCollectionEditor<T extends { id: string }>({
  section,
  value,
  parse,
  serialize,
  validate,
  createRule,
  cloneRule,
  onChange,
  onValidationChange,
  emptyHint,
  renderCard,
}: {
  section: string;
  value: unknown;
  parse: (raw: unknown) => T[];
  serialize: (rules: T[]) => ConfigDoc[] | undefined;
  validate: (rules: T[]) => PayloadRuleValidationIssue[];
  createRule: () => T;
  cloneRule: (rule: T) => T;
  onChange: (next: ConfigDoc[] | undefined) => void;
  onValidationChange?: (firstError: string | null) => void;
  emptyHint: string;
  renderCard: (rule: T, ctx: RuleCollectionContext<T>) => ReactNode;
}) {
  const { t } = useTranslation();
  const [rules, setRules] = useState<T[]>(() => parse(value));
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const lastEmittedSigRef = useRef<string>(JSON.stringify(value ?? null));

  const propSig = JSON.stringify(value ?? null);
  useEffect(() => {
    if (propSig === lastEmittedSigRef.current) return;
    lastEmittedSigRef.current = propSig;
    setRules(parse(value));
  }, [propSig, value, parse]);

  const commitRules = (nextRules: T[]) => {
    setRules(nextRules);
    const wire = serialize(nextRules);
    lastEmittedSigRef.current = JSON.stringify(wire ?? null);
    onChange(wire);
  };

  const issues = useMemo(() => validate(rules), [rules, validate]);

  const issuesByRule = useMemo(() => {
    const map = new Map<number, PayloadRuleValidationIssue[]>();
    for (const issue of issues) {
      const list = map.get(issue.ruleIndex) ?? [];
      list.push(issue);
      map.set(issue.ruleIndex, list);
    }
    return map;
  }, [issues]);

  const firstError = useMemo(
    () => (issues[0] ? formatPayloadRuleIssue(t, issues[0], section) : null),
    [issues, section, t],
  );

  const onValidationChangeRef = useRef(onValidationChange);
  useEffect(() => {
    onValidationChangeRef.current = onValidationChange;
  }, [onValidationChange]);

  useEffect(() => {
    onValidationChangeRef.current?.(firstError);
  }, [firstError]);

  useEffect(() => {
    return () => {
      onValidationChangeRef.current?.(null);
    };
  }, []);

  const isRuleExpanded = (rule: T, index: number, hasIssues: boolean) => {
    const explicit = expandedIds[rule.id];
    if (explicit !== undefined) return explicit;
    if (hasIssues) return true;
    return rules.length <= 2 || index === 0;
  };

  const handleAddRule = () => {
    const created = createRule();
    setExpandedIds((prev) => ({ ...prev, [created.id]: true }));
    commitRules([...rules, created]);
  };

  const handleDuplicateRule = (index: number) => {
    const source = rules[index];
    if (!source) return;
    const copy = cloneRule(source);
    const next = [...rules];
    next.splice(index + 1, 0, copy);
    setExpandedIds((prev) => ({ ...prev, [copy.id]: true }));
    commitRules(next);
  };

  const moveRule = (from: number, to: number) => {
    if (to < 0 || to >= rules.length || from === to) return;
    const moved = rules[from];
    if (!moved) return;
    const next = [...rules];
    next.splice(from, 1);
    next.splice(to, 0, moved);
    commitRules(next);
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">
            {t("config.payloadRules.ruleCount", { count: rules.length })}
          </span>
          {issues.length > 0 ? (
            <Badge variant="destructive" className="h-4.5 gap-1 px-1.5 text-[10px] font-normal">
              <AlertCircle className="size-2.5" />
              {t("config.payloadRules.invalidBadge", { count: issues.length })}
            </Badge>
          ) : null}
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={handleAddRule}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadRules.addRule")}</span>
        </Button>
      </div>

      {rules.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-200 bg-slate-50/40 p-5 text-center dark:border-slate-800 dark:bg-slate-900/30">
          <p className="text-xs font-medium text-slate-600 dark:text-slate-300">
            {t("config.payloadRules.emptyTitle")}
          </p>
          <p className="mx-auto mt-1 max-w-2xl text-[11px] leading-relaxed text-slate-400">{emptyHint}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="mt-3 h-7 gap-1 rounded-lg text-xs"
            onClick={handleAddRule}
          >
            <Plus className="size-3.5" />
            <span>{t("config.payloadRules.addRule")}</span>
          </Button>
        </div>
      ) : (
        <div className="space-y-3">
          {rules.map((rule, index) => {
            const ruleIssues = issuesByRule.get(index) ?? [];
            const expanded = isRuleExpanded(rule, index, ruleIssues.length > 0);
            return (
              <div key={rule.id}>
                {renderCard(rule, {
                  index,
                  total: rules.length,
                  expanded,
                  issues: ruleIssues,
                  onToggle: () =>
                    setExpandedIds((prev) => {
                      const current = isRuleExpanded(rule, index, ruleIssues.length > 0);
                      return { ...prev, [rule.id]: !current };
                    }),
                  onChange: (nextRule) =>
                    commitRules(rules.map((item, i) => (i === index ? nextRule : item))),
                  onMoveUp: () => moveRule(index, index - 1),
                  onMoveDown: () => moveRule(index, index + 1),
                  onDuplicate: () => handleDuplicateRule(index),
                  onDelete: () => commitRules(rules.filter((_, i) => i !== index)),
                })}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------- Summaries

function summarizeModels(t: TFunction, models: PayloadModelRuleDraft[]): string {
  const first = models[0];
  if (!first || !first.name.trim()) return t("config.payloadRules.summaryNoModel");
  const provider = first.provider.trim();
  const proto = first.protocol.trim();
  const from = first.fromProtocol.trim();
  const protoParts = [proto, from ? `← ${from}` : ""].filter(Boolean);
  const head = provider ? `${first.name.trim()} @ ${provider}` : first.name.trim();
  const base = protoParts.length > 0 ? `${head} (${protoParts.join(" ")})` : head;
  return models.length > 1 ? `${base} +${models.length - 1}` : base;
}

function truncateValue(value: string, max = 40): string {
  const singleLine = value.replace(/\s+/g, " ").trim();
  if (singleLine.length <= max) return singleLine;
  return `${singleLine.slice(0, max - 1)}…`;
}

function summarizeParamsRule(t: TFunction, rule: PayloadParamsRuleDraft | PayloadRawRuleDraft): string {
  const first = rule.params.find((row) => row.path.trim() !== "");
  if (!first) return t("config.payloadRules.summaryNoParam");
  const value = "raw" in first ? first.raw : first.kind === "null" ? "null" : first.text;
  const pair = `${first.path.trim()} = ${truncateValue(value) || "…"}`;
  return rule.params.length > 1 ? `${pair} +${rule.params.length - 1}` : pair;
}

function summarizeFilterRule(t: TFunction, rule: PayloadFilterRuleDraft): string {
  const filled = rule.paths.filter((row) => row.value.trim() !== "");
  const first = filled[0];
  if (!first) return t("config.payloadRules.summaryNoParam");
  const base = truncateValue(first.value.trim());
  return filled.length > 1 ? `${base} +${filled.length - 1}` : base;
}

// ---------------------------------------------------------------- Rule cards

function PayloadRuleCard({
  index,
  total,
  expanded,
  issues,
  modelSummary,
  paramSummary,
  onToggle,
  onMoveUp,
  onMoveDown,
  onDuplicate,
  onDelete,
  children,
}: {
  index: number;
  total: number;
  expanded: boolean;
  issues: PayloadRuleValidationIssue[];
  modelSummary: string;
  paramSummary: string;
  onToggle: () => void;
  onMoveUp: () => void;
  onMoveDown: () => void;
  onDuplicate: () => void;
  onDelete: () => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();

  return (
    <div
      className={cn(
        "rounded-xl border bg-slate-50/50 transition-colors dark:bg-slate-900/50",
        issues.length > 0
          ? "border-rose-300/80 dark:border-rose-900/80"
          : "border-slate-200/80 dark:border-slate-800",
      )}
    >
      <div className="flex items-center justify-between gap-2 px-3 py-2.5">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left"
        >
          <ChevronRight
            className={cn(
              "size-3.5 shrink-0 text-slate-400 transition-transform duration-200",
              expanded && "rotate-90",
            )}
          />
          <Badge variant="secondary" className="h-5 shrink-0 px-1.5 font-mono text-[10px]">
            #{index + 1}
          </Badge>
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <span className="truncate font-mono text-xs font-medium text-slate-800 dark:text-slate-100">
              {modelSummary}
            </span>
            <Badge
              variant="outline"
              className="h-4.5 max-w-[20rem] truncate px-1.5 font-mono text-[10px] font-normal"
              title={paramSummary}
            >
              {paramSummary}
            </Badge>
            {issues.length > 0 ? (
              <Badge variant="destructive" className="h-4.5 gap-1 px-1.5 text-[10px] font-normal">
                <AlertCircle className="size-2.5" />
                {t("config.payloadRules.invalidBadge", { count: issues.length })}
              </Badge>
            ) : null}
          </div>
        </button>

        <div className="flex shrink-0 items-center gap-0.5">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
            disabled={index === 0}
            title={t("config.payloadRules.moveUp")}
            onClick={onMoveUp}
          >
            <ArrowUp className="size-3.5" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
            disabled={index === total - 1}
            title={t("config.payloadRules.moveDown")}
            onClick={onMoveDown}
          >
            <ArrowDown className="size-3.5" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
            title={t("config.payloadRules.duplicate")}
            onClick={onDuplicate}
          >
            <Copy className="size-3.5" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-rose-500 hover:text-rose-600"
            title={t("config.payloadRules.deleteRule")}
            onClick={onDelete}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      </div>

      {expanded ? (
        <div className="space-y-4 border-t border-slate-200/70 p-3.5 dark:border-slate-800">
          {issues.length > 0 ? (
            <div className="rounded-lg border border-rose-200 bg-rose-50/80 px-3 py-2 text-[11px] text-rose-700 dark:border-rose-900/70 dark:bg-rose-950/40 dark:text-rose-300">
              <ul className="list-disc space-y-0.5 pl-4">
                {issues.map((issue, i) => (
                  <li key={`${issue.code}-${issue.itemIndex ?? "x"}-${i}`}>{formatIssueDetail(t, issue)}</li>
                ))}
              </ul>
            </div>
          ) : null}
          {children}
        </div>
      ) : null}
    </div>
  );
}

function PayloadParamsRuleCard({
  rule,
  ctx,
}: {
  rule: PayloadParamsRuleDraft;
  ctx: RuleCollectionContext<PayloadParamsRuleDraft>;
}) {
  const { t } = useTranslation();
  return (
    <PayloadRuleCard
      index={ctx.index}
      total={ctx.total}
      expanded={ctx.expanded}
      issues={ctx.issues}
      modelSummary={summarizeModels(t, rule.models)}
      paramSummary={summarizeParamsRule(t, rule)}
      onToggle={ctx.onToggle}
      onMoveUp={ctx.onMoveUp}
      onMoveDown={ctx.onMoveDown}
      onDuplicate={ctx.onDuplicate}
      onDelete={ctx.onDelete}
    >
      <PayloadModelsEditor
        models={rule.models}
        tPrefix="config.payloadRules"
        onChange={(models) => ctx.onChange({ ...rule, models })}
      />
      <div className="border-t border-slate-200/70 pt-4 dark:border-slate-800">
        <ParamsRowsEditor
          rows={rule.params}
          onChange={(params) => ctx.onChange({ ...rule, params })}
        />
      </div>
    </PayloadRuleCard>
  );
}

function PayloadRawRuleCard({
  rule,
  ctx,
}: {
  rule: PayloadRawRuleDraft;
  ctx: RuleCollectionContext<PayloadRawRuleDraft>;
}) {
  const { t } = useTranslation();
  return (
    <PayloadRuleCard
      index={ctx.index}
      total={ctx.total}
      expanded={ctx.expanded}
      issues={ctx.issues}
      modelSummary={summarizeModels(t, rule.models)}
      paramSummary={summarizeParamsRule(t, rule)}
      onToggle={ctx.onToggle}
      onMoveUp={ctx.onMoveUp}
      onMoveDown={ctx.onMoveDown}
      onDuplicate={ctx.onDuplicate}
      onDelete={ctx.onDelete}
    >
      <PayloadModelsEditor
        models={rule.models}
        tPrefix="config.payloadRules"
        onChange={(models) => ctx.onChange({ ...rule, models })}
      />
      <div className="border-t border-slate-200/70 pt-4 dark:border-slate-800">
        <RawParamsRowsEditor
          rows={rule.params}
          onChange={(params) => ctx.onChange({ ...rule, params })}
        />
      </div>
    </PayloadRuleCard>
  );
}

function PayloadFilterRuleCard({
  rule,
  ctx,
}: {
  rule: PayloadFilterRuleDraft;
  ctx: RuleCollectionContext<PayloadFilterRuleDraft>;
}) {
  const { t } = useTranslation();
  return (
    <PayloadRuleCard
      index={ctx.index}
      total={ctx.total}
      expanded={ctx.expanded}
      issues={ctx.issues}
      modelSummary={summarizeModels(t, rule.models)}
      paramSummary={summarizeFilterRule(t, rule)}
      onToggle={ctx.onToggle}
      onMoveUp={ctx.onMoveUp}
      onMoveDown={ctx.onMoveDown}
      onDuplicate={ctx.onDuplicate}
      onDelete={ctx.onDelete}
    >
      <PayloadModelsEditor
        models={rule.models}
        tPrefix="config.payloadRules"
        onChange={(models) => ctx.onChange({ ...rule, models })}
      />
      <div className="border-t border-slate-200/70 pt-4 dark:border-slate-800">
        <FilterPathsEditor
          rows={rule.paths}
          onChange={(paths) => ctx.onChange({ ...rule, paths })}
        />
      </div>
    </PayloadRuleCard>
  );
}

// ---------------------------------------------------------------- Param editors

function convertParamText(kind: PayloadParamValueKind, text: string): string {
  if (kind === "boolean") return text === "false" ? "false" : "true";
  if (kind === "null") return "";
  return text;
}

function ParamsRowsEditor({
  rows,
  onChange,
}: {
  rows: PayloadParamRowDraft[];
  onChange: (next: PayloadParamRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  const updateRow = (idx: number, patch: Partial<PayloadParamRowDraft>) => {
    onChange(rows.map((row, i) => (i === idx ? { ...row, ...patch } : row)));
  };

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <Label className="text-xs font-medium">{t("config.payloadRules.paramsTitle")}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadRules.paramsHint")}
          </p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={() => onChange([...rows, createEmptyParamRow()])}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadRules.addParam")}</span>
        </Button>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t("config.payloadRules.paramsEmpty")}
        </p>
      ) : (
        <div className="space-y-2">
          {rows.map((row, idx) => {
            const invalidValue = isPayloadParamValueInvalid(row);
            return (
              <div
                key={row.id}
                className="space-y-1.5 rounded-xl border border-slate-200/70 bg-white/80 p-2.5 dark:border-slate-800 dark:bg-slate-950/50"
              >
                <div className="flex items-center gap-1.5">
                  <Input
                    className={cn(
                      "h-8 flex-1 rounded-lg font-mono text-xs",
                      row.path.trim() === "" && "border-rose-400 focus-visible:ring-rose-500/20",
                    )}
                    value={row.path}
                    placeholder={t("config.payloadRules.paramPathPlaceholder")}
                    onChange={(e) => updateRow(idx, { path: e.target.value })}
                  />
                  <Select
                    value={row.kind}
                    onValueChange={(val) => {
                      const kind = val as PayloadParamValueKind;
                      updateRow(idx, { kind, text: convertParamText(kind, row.text) });
                    }}
                  >
                    <SelectTrigger className="h-8 w-28 rounded-lg text-[11px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent className="rounded-xl">
                      <SelectItem value="string">{t("config.payloadRules.valueKindString")}</SelectItem>
                      <SelectItem value="number">{t("config.payloadRules.valueKindNumber")}</SelectItem>
                      <SelectItem value="boolean">{t("config.payloadRules.valueKindBoolean")}</SelectItem>
                      <SelectItem value="null">{t("config.payloadRules.valueKindNull")}</SelectItem>
                      <SelectItem value="json">{t("config.payloadRules.valueKindJson")}</SelectItem>
                    </SelectContent>
                  </Select>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 shrink-0 rounded-lg text-rose-500 hover:text-rose-600"
                    title={t("common.delete")}
                    onClick={() => onChange(rows.filter((_, i) => i !== idx))}
                  >
                    <Trash2 className="size-3.5" />
                  </Button>
                </div>

                {row.kind === "boolean" ? (
                  <Select
                    value={row.text === "false" ? "false" : "true"}
                    onValueChange={(val) => updateRow(idx, { text: val })}
                  >
                    <SelectTrigger className="h-8 w-full rounded-lg font-mono text-xs">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent className="rounded-xl">
                      <SelectItem value="true" className="font-mono text-xs">
                        true
                      </SelectItem>
                      <SelectItem value="false" className="font-mono text-xs">
                        false
                      </SelectItem>
                    </SelectContent>
                  </Select>
                ) : row.kind === "null" ? (
                  <Input
                    className="h-8 w-full rounded-lg font-mono text-xs text-slate-400"
                    value="null"
                    disabled
                  />
                ) : row.kind === "json" ? (
                  <Textarea
                    className={cn(
                      "min-h-16 w-full resize-y rounded-lg font-mono text-xs",
                      invalidValue && "border-rose-400 focus-visible:ring-rose-500/20",
                    )}
                    value={row.text}
                    placeholder={t("config.payloadRules.paramValuePlaceholderJson")}
                    spellCheck={false}
                    onChange={(e) => updateRow(idx, { text: e.target.value })}
                  />
                ) : (
                  <Input
                    className={cn(
                      "h-8 w-full rounded-lg font-mono text-xs",
                      invalidValue && "border-rose-400 focus-visible:ring-rose-500/20",
                    )}
                    value={row.text}
                    placeholder={
                      row.kind === "number"
                        ? t("config.payloadRules.paramValuePlaceholderNumber")
                        : t("config.payloadRules.paramValuePlaceholderString")
                    }
                    onChange={(e) => updateRow(idx, { text: e.target.value })}
                  />
                )}

                {invalidValue ? (
                  <p className="text-[10px] text-rose-500">
                    {t(
                      row.kind === "number"
                        ? "config.payloadRules.errors.param_number_invalid"
                        : "config.payloadRules.errors.param_json_invalid",
                      { item: idx + 1 },
                    )}
                  </p>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function RawParamsRowsEditor({
  rows,
  onChange,
}: {
  rows: PayloadRawParamRowDraft[];
  onChange: (next: PayloadRawParamRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  const updateRow = (idx: number, patch: Partial<PayloadRawParamRowDraft>) => {
    onChange(rows.map((row, i) => (i === idx ? { ...row, ...patch } : row)));
  };

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <Label className="text-xs font-medium">{t("config.payloadRules.rawParamsTitle")}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadRules.rawParamsHint")}
          </p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={() => onChange([...rows, createEmptyRawParamRow()])}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadRules.addParam")}</span>
        </Button>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t("config.payloadRules.paramsEmpty")}
        </p>
      ) : (
        <div className="space-y-2">
          {rows.map((row, idx) => {
            const invalidValue = isPayloadRawValueInvalid(row);
            return (
              <div
                key={row.id}
                className="space-y-1.5 rounded-xl border border-slate-200/70 bg-white/80 p-2.5 dark:border-slate-800 dark:bg-slate-950/50"
              >
                <div className="flex items-center gap-1.5">
                  <Input
                    className={cn(
                      "h-8 flex-1 rounded-lg font-mono text-xs",
                      row.path.trim() === "" && "border-rose-400 focus-visible:ring-rose-500/20",
                    )}
                    value={row.path}
                    placeholder={t("config.payloadRules.paramPathPlaceholder")}
                    onChange={(e) => updateRow(idx, { path: e.target.value })}
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 shrink-0 rounded-lg text-rose-500 hover:text-rose-600"
                    title={t("common.delete")}
                    onClick={() => onChange(rows.filter((_, i) => i !== idx))}
                  >
                    <Trash2 className="size-3.5" />
                  </Button>
                </div>
                <Textarea
                  className={cn(
                    "min-h-16 w-full resize-y rounded-lg font-mono text-xs",
                    invalidValue && "border-rose-400 focus-visible:ring-rose-500/20",
                  )}
                  value={row.raw}
                  placeholder={t("config.payloadRules.rawParamPlaceholder")}
                  spellCheck={false}
                  onChange={(e) => updateRow(idx, { raw: e.target.value })}
                />
                {invalidValue ? (
                  <p className="text-[10px] text-rose-500">
                    {t(
                      row.raw.trim() === ""
                        ? "config.payloadRules.errors.raw_value_empty"
                        : "config.payloadRules.errors.raw_value_invalid_json",
                      { item: idx + 1 },
                    )}
                  </p>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

function FilterPathsEditor({
  rows,
  onChange,
}: {
  rows: PayloadStringRowDraft[];
  onChange: (next: PayloadStringRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <Label className="text-xs font-medium">{t("config.payloadRules.filterPathsTitle")}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadRules.filterPathsHint")}
          </p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={() => onChange([...rows, createEmptyStringRow("")])}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadRules.addFilterPath")}</span>
        </Button>
      </div>

      {rows.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t("config.payloadRules.filterPathsEmpty")}
        </p>
      ) : (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="flex items-center gap-1.5">
              <span className="w-5 shrink-0 text-center font-mono text-[10px] text-slate-400">
                {idx + 1}
              </span>
              <Input
                className={cn(
                  "h-8 flex-1 rounded-lg font-mono text-xs",
                  row.value.trim() === "" && "border-rose-400 focus-visible:ring-rose-500/20",
                )}
                value={row.value}
                placeholder={t("config.payloadRules.filterPathPlaceholder")}
                onChange={(e) =>
                  onChange(rows.map((item, i) => (i === idx ? { ...item, value: e.target.value } : item)))
                }
              />
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="size-7 shrink-0 rounded-lg text-rose-500 hover:text-rose-600"
                title={t("common.delete")}
                onClick={() => onChange(rows.filter((_, i) => i !== idx))}
              >
                <Trash2 className="size-3.5" />
              </Button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
