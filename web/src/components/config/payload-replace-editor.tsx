import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  AlertCircle,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ChevronRight,
  Copy,
  Plus,
  Replace,
  SlidersHorizontal,
  Trash2,
} from "lucide-react";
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
import {
  PAYLOAD_FROM_PROTOCOLS,
  PAYLOAD_PROTOCOLS,
  PAYLOAD_REPLACE_ROLES,
  cloneReplaceRuleDraft,
  countModelAdvancedConditions,
  createDefaultReplaceRule,
  createEmptyHeaderRow,
  createEmptyMatchRow,
  createEmptyModelRule,
  createEmptyReplacement,
  createEmptyStringRow,
  parsePayloadReplaceRules,
  parsePositionsText,
  serializePayloadReplaceRules,
  validatePayloadReplaceDrafts,
  type ConfigDoc,
  type MatchValueKind,
  type PayloadHeaderRowDraft,
  type PayloadMatchRowDraft,
  type PayloadModelRuleDraft,
  type PayloadReplaceRuleDraft,
  type PayloadReplaceTargetDraft,
  type PayloadReplaceValidationIssue,
  type PayloadReplacementDraft,
  type PayloadStringRowDraft,
} from "@/components/config/payload-replace-model";

const ANY_SENTINEL = "__any__";

export function formatPayloadReplaceIssue(t: TFunction, issue: PayloadReplaceValidationIssue): string {
  const detail = t(`config.payloadReplace.errors.${issue.code}`, {
    item: issue.itemIndex !== undefined ? issue.itemIndex + 1 : undefined,
    field: issue.field,
  });
  return t("config.payloadReplace.errors.rulePrefix", {
    rule: issue.ruleIndex + 1,
    message: detail,
  });
}

function formatIssueDetail(t: TFunction, issue: PayloadReplaceValidationIssue): string {
  return t(`config.payloadReplace.errors.${issue.code}`, {
    item: issue.itemIndex !== undefined ? issue.itemIndex + 1 : undefined,
    field: issue.field,
  });
}

function moveItem<T>(list: T[], from: number, to: number): T[] {
  if (to < 0 || to >= list.length || from === to) return list;
  const next = [...list];
  const moved = next[from];
  if (moved === undefined) return list;
  next.splice(from, 1);
  next.splice(to, 0, moved);
  return next;
}

export function PayloadReplaceEditor({
  value,
  onChange,
  onValidationChange,
}: {
  value: unknown;
  onChange: (nextReplace: ConfigDoc[] | undefined) => void;
  onValidationChange?: (firstError: string | null) => void;
}) {
  const { t } = useTranslation();
  const [rules, setRules] = useState<PayloadReplaceRuleDraft[]>(() => parsePayloadReplaceRules(value));
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const lastEmittedSigRef = useRef<string>(JSON.stringify(value ?? null));

  const propSig = JSON.stringify(value ?? null);
  useEffect(() => {
    if (propSig === lastEmittedSigRef.current) return;
    lastEmittedSigRef.current = propSig;
    setRules(parsePayloadReplaceRules(value));
  }, [propSig, value]);

  const issues = useMemo(() => validatePayloadReplaceDrafts(rules), [rules]);

  const issuesByRule = useMemo(() => {
    const map = new Map<number, PayloadReplaceValidationIssue[]>();
    for (const issue of issues) {
      const list = map.get(issue.ruleIndex) ?? [];
      list.push(issue);
      map.set(issue.ruleIndex, list);
    }
    return map;
  }, [issues]);

  const firstError = useMemo(
    () => (issues[0] ? formatPayloadReplaceIssue(t, issues[0]) : null),
    [issues, t],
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

  const commitRules = (nextRules: PayloadReplaceRuleDraft[]) => {
    setRules(nextRules);
    const wire = serializePayloadReplaceRules(nextRules);
    lastEmittedSigRef.current = JSON.stringify(wire ?? null);
    onChange(wire);
  };

  const handleAddRule = () => {
    const created = createDefaultReplaceRule();
    setExpandedIds((prev) => ({ ...prev, [created.id]: true }));
    commitRules([...rules, created]);
  };

  const handleDuplicateRule = (index: number) => {
    const source = rules[index];
    if (!source) return;
    const copy = cloneReplaceRuleDraft(source);
    const next = [...rules];
    next.splice(index + 1, 0, copy);
    setExpandedIds((prev) => ({ ...prev, [copy.id]: true }));
    commitRules(next);
  };

  const isRuleExpanded = (rule: PayloadReplaceRuleDraft, index: number, hasIssues: boolean) => {
    const explicit = expandedIds[rule.id];
    if (explicit !== undefined) return explicit;
    if (hasIssues) return true;
    return rules.length <= 2 || index === 0;
  };

  const toggleRuleExpanded = (rule: PayloadReplaceRuleDraft, index: number, hasIssues: boolean) => {
    const currentOpen = isRuleExpanded(rule, index, hasIssues);
    setExpandedIds((prev) => ({ ...prev, [rule.id]: !currentOpen }));
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <h4 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wider text-slate-400">
            <Replace className="size-3.5 text-indigo-500" />
            <span>{t("config.payloadReplace.title")}</span>
            {rules.length > 0 ? (
              <Badge variant="outline" className="h-4.5 px-1.5 font-mono text-[10px] font-normal normal-case">
                {t("config.payloadReplace.ruleCount", { count: rules.length })}
              </Badge>
            ) : null}
          </h4>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">{t("config.payloadReplace.hint")}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={handleAddRule}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadReplace.addRule")}</span>
        </Button>
      </div>

      {rules.length === 0 ? (
        <div className="rounded-xl border border-dashed border-slate-200 bg-slate-50/40 p-5 text-center dark:border-slate-800 dark:bg-slate-900/30">
          <p className="text-xs font-medium text-slate-600 dark:text-slate-300">
            {t("config.payloadReplace.emptyTitle")}
          </p>
          <p className="mx-auto mt-1 max-w-xl text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadReplace.emptyHint")}
          </p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="mt-3 h-7 gap-1 rounded-lg text-xs"
            onClick={handleAddRule}
          >
            <Plus className="size-3.5" />
            <span>{t("config.payloadReplace.addRule")}</span>
          </Button>
        </div>
      ) : (
        <div className="space-y-3">
          {rules.map((rule, index) => {
            const ruleIssues = issuesByRule.get(index) ?? [];
            const expanded = isRuleExpanded(rule, index, ruleIssues.length > 0);
            return (
              <PayloadReplaceRuleCard
                key={rule.id}
                rule={rule}
                index={index}
                total={rules.length}
                expanded={expanded}
                issues={ruleIssues}
                onToggle={() => toggleRuleExpanded(rule, index, ruleIssues.length > 0)}
                onChange={(nextRule) => commitRules(rules.map((r, i) => (i === index ? nextRule : r)))}
                onMoveUp={() => commitRules(moveItem(rules, index, index - 1))}
                onMoveDown={() => commitRules(moveItem(rules, index, index + 1))}
                onDuplicate={() => handleDuplicateRule(index)}
                onDelete={() => commitRules(rules.filter((_, i) => i !== index))}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------- Rule Card

function PayloadReplaceRuleCard({
  rule,
  index,
  total,
  expanded,
  issues,
  onToggle,
  onChange,
  onMoveUp,
  onMoveDown,
  onDuplicate,
  onDelete,
}: {
  rule: PayloadReplaceRuleDraft;
  index: number;
  total: number;
  expanded: boolean;
  issues: PayloadReplaceValidationIssue[];
  onToggle: () => void;
  onChange: (next: PayloadReplaceRuleDraft) => void;
  onMoveUp: () => void;
  onMoveDown: () => void;
  onDuplicate: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation();

  const modelSummary = useMemo(() => {
    const first = rule.models[0];
    if (!first || !first.name.trim()) return t("config.payloadReplace.summaryNoModel");
    const protoParts = [first.protocol.trim(), first.fromProtocol.trim() ? `← ${first.fromProtocol.trim()}` : ""].filter(
      Boolean,
    );
    const base = protoParts.length > 0 ? `${first.name.trim()} (${protoParts.join(" ")})` : first.name.trim();
    return rule.models.length > 1 ? `${base} +${rule.models.length - 1}` : base;
  }, [rule.models, t]);

  const targetSummary = useMemo(() => {
    if (rule.target.mode === "paths") {
      const count = rule.target.paths.filter((p) => p.value.trim() !== "").length;
      return t("config.payloadReplace.summaryPaths", { count });
    }
    const roleLabel = rule.target.role || t("config.payloadReplace.summaryRoleUnset");
    if (rule.target.scope === "all") {
      return t("config.payloadReplace.summaryRoleAll", { role: roleLabel });
    }
    const parsed = parsePositionsText(rule.target.positionsText);
    const posText = parsed.validNumbers.length > 0 ? parsed.validNumbers.join(", ") : "?";
    return t("config.payloadReplace.summaryRolePositions", { role: roleLabel, positions: posText });
  }, [rule.target, t]);

  return (
    <div
      className={cn(
        "rounded-xl border bg-slate-50/50 transition-colors dark:bg-slate-900/50",
        issues.length > 0
          ? "border-rose-300/80 dark:border-rose-900/80"
          : "border-slate-200/80 dark:border-slate-800",
      )}
    >
      {/* Header */}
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
            <Badge variant="outline" className="h-4.5 px-1.5 font-mono text-[10px] font-normal">
              {targetSummary}
            </Badge>
            <Badge variant="outline" className="h-4.5 px-1.5 text-[10px] font-normal text-slate-500">
              {t("config.payloadReplace.summaryReplacements", { count: rule.replacements.length })}
            </Badge>
            {issues.length > 0 ? (
              <Badge variant="destructive" className="h-4.5 gap-1 px-1.5 text-[10px] font-normal">
                <AlertCircle className="size-2.5" />
                {t("config.payloadReplace.invalidBadge", { count: issues.length })}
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
            title={t("config.payloadReplace.moveUp")}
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
            title={t("config.payloadReplace.moveDown")}
            onClick={onMoveDown}
          >
            <ArrowDown className="size-3.5" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
            title={t("config.payloadReplace.duplicate")}
            onClick={onDuplicate}
          >
            <Copy className="size-3.5" />
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-7 rounded-lg text-rose-500 hover:text-rose-600"
            title={t("config.payloadReplace.deleteRule")}
            onClick={onDelete}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      </div>

      {/* Body */}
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

          {/* 1. Models */}
          <ModelsSection
            models={rule.models}
            onChange={(models) => onChange({ ...rule, models })}
          />

          {/* 2. Target */}
          <div className="border-t border-slate-200/70 pt-4 dark:border-slate-800">
            <TargetSection
              target={rule.target}
              onChange={(target) => onChange({ ...rule, target })}
            />
          </div>

          {/* 3. Replacements */}
          <div className="border-t border-slate-200/70 pt-4 dark:border-slate-800">
            <ReplacementsSection
              replacements={rule.replacements}
              onChange={(replacements) => onChange({ ...rule, replacements })}
            />
          </div>
        </div>
      ) : null}
    </div>
  );
}

// ---------------------------------------------------------------- Models Section

function ModelsSection({
  models,
  onChange,
}: {
  models: PayloadModelRuleDraft[];
  onChange: (next: PayloadModelRuleDraft[]) => void;
}) {
  const { t } = useTranslation();

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <Label className="text-xs font-medium">{t("config.payloadReplace.modelsTitle")}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadReplace.modelsHint")}
          </p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-7 shrink-0 gap-1 rounded-lg text-xs"
          onClick={() => onChange([...models, createEmptyModelRule("*")])}
        >
          <Plus className="size-3.5" />
          <span>{t("config.payloadReplace.addModel")}</span>
        </Button>
      </div>

      {models.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t("config.payloadReplace.emptyModels")}
        </p>
      ) : (
        <div className="space-y-2">
          {models.map((model, idx) => (
            <ModelRuleRow
              key={model.id}
              model={model}
              onChange={(nextModel) => onChange(models.map((m, i) => (i === idx ? nextModel : m)))}
              onDelete={() => onChange(models.filter((_, i) => i !== idx))}
            />
          ))}
        </div>
      )}
    </div>
  );
}

function ModelRuleRow({
  model,
  onChange,
  onDelete,
}: {
  model: PayloadModelRuleDraft;
  onChange: (next: PayloadModelRuleDraft) => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation();
  const condCount = countModelAdvancedConditions(model);
  const [showAdvanced, setShowAdvanced] = useState(() => condCount > 0);

  const protocolOptions = useMemo(() => {
    const list: string[] = [...PAYLOAD_PROTOCOLS];
    const current = model.protocol.trim();
    if (current && !list.includes(current)) list.push(current);
    return list;
  }, [model.protocol]);

  const fromProtocolOptions = useMemo(() => {
    const list: string[] = [...PAYLOAD_FROM_PROTOCOLS];
    const current = model.fromProtocol.trim();
    if (current && !list.includes(current)) list.push(current);
    return list;
  }, [model.fromProtocol]);

  return (
    <div className="rounded-xl border border-slate-200/70 bg-white/80 p-3 dark:border-slate-800 dark:bg-slate-950/50">
      <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[1fr_11rem_10rem_auto] sm:items-end">
        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.modelNameLabel")}</Label>
          <Input
            className={cn(
              "h-8 rounded-lg font-mono text-xs",
              model.name.trim() === "" && "border-rose-400 focus-visible:ring-rose-500/20",
            )}
            value={model.name}
            placeholder={t("config.payloadReplace.modelNamePlaceholder")}
            onChange={(e) => onChange({ ...model, name: e.target.value })}
          />
        </div>

        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.protocolLabel")}</Label>
          <Select
            value={model.protocol.trim() || ANY_SENTINEL}
            onValueChange={(val) => onChange({ ...model, protocol: val === ANY_SENTINEL ? "" : val })}
          >
            <SelectTrigger className="h-8 rounded-lg font-mono text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent className="rounded-xl">
              <SelectItem value={ANY_SENTINEL}>{t("config.payloadReplace.anyProtocol")}</SelectItem>
              {protocolOptions.map((p) => (
                <SelectItem key={p} value={p} className="font-mono text-xs">
                  {p}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.fromProtocolLabel")}</Label>
          <Select
            value={model.fromProtocol.trim() || ANY_SENTINEL}
            onValueChange={(val) => onChange({ ...model, fromProtocol: val === ANY_SENTINEL ? "" : val })}
          >
            <SelectTrigger className="h-8 rounded-lg font-mono text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent className="rounded-xl">
              <SelectItem value={ANY_SENTINEL}>{t("config.payloadReplace.anyFromProtocol")}</SelectItem>
              {fromProtocolOptions.map((p) => (
                <SelectItem key={p} value={p} className="font-mono text-xs">
                  {p}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="flex items-center justify-end gap-1">
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-8 rounded-lg text-rose-500 hover:text-rose-600"
            title={t("common.delete")}
            onClick={onDelete}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      </div>

      {/* Collapsible Advanced Conditions */}
      <div className="mt-2.5 border-t border-slate-100 pt-2 dark:border-slate-800/80">
        <button
          type="button"
          onClick={() => setShowAdvanced((v) => !v)}
          aria-expanded={showAdvanced}
          className="flex cursor-pointer items-center gap-1.5 text-[11px] font-medium text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200"
        >
          <SlidersHorizontal className="size-3" />
          <span>{t("config.payloadReplace.advancedConditions")}</span>
          {condCount > 0 ? (
            <Badge variant="secondary" className="h-4 px-1.5 font-mono text-[10px]">
              {t("config.payloadReplace.advancedConditionsCount", { count: condCount })}
            </Badge>
          ) : null}
          <ChevronRight
            className={cn("size-3 transition-transform duration-150", showAdvanced && "rotate-90")}
          />
        </button>

        {showAdvanced ? (
          <div className="mt-3 space-y-3.5 rounded-lg bg-slate-50/70 p-3 dark:bg-slate-900/50">
            <HeaderRowsEditor
              rows={model.headers}
              onChange={(headers) => onChange({ ...model, headers })}
            />
            <MatchRowsEditor
              label={t("config.payloadReplace.matchLabel")}
              hint={t("config.payloadReplace.matchHint")}
              rows={model.match}
              onChange={(match) => onChange({ ...model, match })}
            />
            <MatchRowsEditor
              label={t("config.payloadReplace.notMatchLabel")}
              hint={t("config.payloadReplace.notMatchHint")}
              rows={model.notMatch}
              onChange={(notMatch) => onChange({ ...model, notMatch })}
            />
            <PathListEditor
              label={t("config.payloadReplace.existLabel")}
              addLabel={t("config.payloadReplace.addPathCondition")}
              placeholder={t("config.payloadReplace.existPathPlaceholder")}
              rows={model.exist}
              onChange={(exist) => onChange({ ...model, exist })}
            />
            <PathListEditor
              label={t("config.payloadReplace.notExistLabel")}
              addLabel={t("config.payloadReplace.addPathCondition")}
              placeholder={t("config.payloadReplace.notExistPathPlaceholder")}
              rows={model.notExist}
              onChange={(notExist) => onChange({ ...model, notExist })}
            />
          </div>
        ) : null}
      </div>
    </div>
  );
}

function HeaderRowsEditor({
  rows,
  onChange,
}: {
  rows: PayloadHeaderRowDraft[];
  onChange: (next: PayloadHeaderRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <div>
          <p className="text-[11px] font-medium text-slate-700 dark:text-slate-300">
            {t("config.payloadReplace.headersLabel")}
          </p>
          <p className="text-[10px] text-slate-400">{t("config.payloadReplace.headersHint")}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-6.5 gap-1 rounded-md px-2 text-[11px]"
          onClick={() => onChange([...rows, createEmptyHeaderRow()])}
        >
          <Plus className="size-3" />
          {t("config.payloadReplace.addHeader")}
        </Button>
      </div>
      {rows.length > 0 ? (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="flex items-center gap-1.5">
              <Input
                className="h-7.5 flex-1 rounded-lg font-mono text-xs"
                value={row.key}
                placeholder={t("config.payloadReplace.headerKeyPlaceholder")}
                onChange={(e) =>
                  onChange(rows.map((item, i) => (i === idx ? { ...item, key: e.target.value } : item)))
                }
              />
              <Input
                className="h-7.5 flex-1 rounded-lg font-mono text-xs"
                value={row.value}
                placeholder={t("config.payloadReplace.headerValuePlaceholder")}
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
                <Trash2 className="size-3" />
              </Button>
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function MatchRowsEditor({
  label,
  hint,
  rows,
  onChange,
}: {
  label: string;
  hint: string;
  rows: PayloadMatchRowDraft[];
  onChange: (next: PayloadMatchRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  const updateRow = (idx: number, patch: Partial<PayloadMatchRowDraft>) => {
    onChange(rows.map((item, i) => (i === idx ? { ...item, ...patch } : item)));
  };

  return (
    <div className="space-y-1.5 border-t border-slate-200/60 pt-2.5 dark:border-slate-800/80">
      <div className="flex items-center justify-between gap-2">
        <div>
          <p className="text-[11px] font-medium text-slate-700 dark:text-slate-300">{label}</p>
          <p className="text-[10px] text-slate-400">{hint}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-6.5 gap-1 rounded-md px-2 text-[11px]"
          onClick={() => onChange([...rows, createEmptyMatchRow()])}
        >
          <Plus className="size-3" />
          {t("config.payloadReplace.addCondition")}
        </Button>
      </div>
      {rows.length > 0 ? (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="grid grid-cols-1 gap-1.5 sm:grid-cols-[1fr_6.5rem_1fr_auto] sm:items-center">
              <Input
                className="h-7.5 rounded-lg font-mono text-xs"
                value={row.path}
                placeholder={t("config.payloadReplace.jsonPathPlaceholder")}
                onChange={(e) => updateRow(idx, { path: e.target.value })}
              />
              <Select
                value={row.kind}
                onValueChange={(val) => {
                  const kind = val as MatchValueKind;
                  const text =
                    kind === "boolean"
                      ? row.text === "false"
                        ? "false"
                        : "true"
                      : kind === "null"
                        ? ""
                        : row.text;
                  updateRow(idx, { kind, text });
                }}
              >
                <SelectTrigger className="h-7.5 rounded-lg text-[11px]">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent className="rounded-xl">
                  <SelectItem value="string">{t("config.payloadReplace.valueKindString")}</SelectItem>
                  <SelectItem value="number">{t("config.payloadReplace.valueKindNumber")}</SelectItem>
                  <SelectItem value="boolean">{t("config.payloadReplace.valueKindBoolean")}</SelectItem>
                  <SelectItem value="null">{t("config.payloadReplace.valueKindNull")}</SelectItem>
                  <SelectItem value="json">{t("config.payloadReplace.valueKindJson")}</SelectItem>
                </SelectContent>
              </Select>
              {row.kind === "boolean" ? (
                <Select
                  value={row.text === "false" ? "false" : "true"}
                  onValueChange={(val) => updateRow(idx, { text: val })}
                >
                  <SelectTrigger className="h-7.5 rounded-lg font-mono text-xs">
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
                <Input className="h-7.5 rounded-lg font-mono text-xs text-slate-400" value="null" disabled />
              ) : (
                <Input
                  className="h-7.5 rounded-lg font-mono text-xs"
                  value={row.text}
                  placeholder={
                    row.kind === "number"
                      ? t("config.payloadReplace.valuePlaceholderNumber")
                      : row.kind === "json"
                        ? t("config.payloadReplace.valuePlaceholderJson")
                        : t("config.payloadReplace.valuePlaceholderString")
                  }
                  onChange={(e) => updateRow(idx, { text: e.target.value })}
                />
              )}
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="size-7 shrink-0 rounded-lg text-rose-500 hover:text-rose-600"
                title={t("common.delete")}
                onClick={() => onChange(rows.filter((_, i) => i !== idx))}
              >
                <Trash2 className="size-3" />
              </Button>
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

function PathListEditor({
  label,
  addLabel,
  placeholder,
  rows,
  onChange,
}: {
  label: string;
  addLabel: string;
  placeholder: string;
  rows: PayloadStringRowDraft[];
  onChange: (next: PayloadStringRowDraft[]) => void;
}) {
  const { t } = useTranslation();

  return (
    <div className="space-y-1.5 border-t border-slate-200/60 pt-2.5 dark:border-slate-800/80">
      <div className="flex items-center justify-between gap-2">
        <p className="text-[11px] font-medium text-slate-700 dark:text-slate-300">{label}</p>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-6.5 gap-1 rounded-md px-2 text-[11px]"
          onClick={() => onChange([...rows, createEmptyStringRow("")])}
        >
          <Plus className="size-3" />
          {addLabel}
        </Button>
      </div>
      {rows.length > 0 ? (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="flex items-center gap-1.5">
              <Input
                className="h-7.5 flex-1 rounded-lg font-mono text-xs"
                value={row.value}
                placeholder={placeholder}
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
                <Trash2 className="size-3" />
              </Button>
            </div>
          ))}
        </div>
      ) : null}
    </div>
  );
}

// ---------------------------------------------------------------- Target Section

function TargetSection({
  target,
  onChange,
}: {
  target: PayloadReplaceTargetDraft;
  onChange: (next: PayloadReplaceTargetDraft) => void;
}) {
  const { t } = useTranslation();

  const patchTarget = (patch: Partial<PayloadReplaceTargetDraft>) => {
    onChange({
      ...target,
      ...patch,
      conflictPathsRole: undefined,
      conflictAllPositions: undefined,
    });
  };

  const parsedPositions = useMemo(
    () => parsePositionsText(target.positionsText),
    [target.positionsText],
  );

  const isRoleValid = (PAYLOAD_REPLACE_ROLES as readonly string[]).includes(target.role);

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Label className="text-xs font-medium">{t("config.payloadReplace.targetTitle")}</Label>
        <div className="inline-flex rounded-lg border border-slate-200 bg-white p-0.5 dark:border-slate-800 dark:bg-slate-950">
          <button
            type="button"
            onClick={() =>
              patchTarget({
                mode: "role",
                role: isRoleValid ? target.role : "user",
              })
            }
            className={cn(
              "cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors",
              target.mode === "role"
                ? "bg-primary text-primary-foreground shadow-2xs"
                : "text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200",
            )}
          >
            {t("config.payloadReplace.targetModeRole")}
          </button>
          <button
            type="button"
            onClick={() =>
              patchTarget({
                mode: "paths",
                paths: target.paths.length > 0 ? target.paths : [createEmptyStringRow("")],
              })
            }
            className={cn(
              "cursor-pointer rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors",
              target.mode === "paths"
                ? "bg-primary text-primary-foreground shadow-2xs"
                : "text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200",
            )}
          >
            {t("config.payloadReplace.targetModePaths")}
          </button>
        </div>
      </div>

      {target.mode === "role" ? (
        <div className="space-y-3 rounded-xl border border-slate-200/70 bg-white/80 p-3 dark:border-slate-800 dark:bg-slate-950/50">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1">
              <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.roleLabel")}</Label>
              <Select
                value={isRoleValid ? target.role : undefined}
                onValueChange={(val) => patchTarget({ role: val })}
              >
                <SelectTrigger
                  className={cn(
                    "h-8 rounded-lg text-xs",
                    !isRoleValid && "border-rose-400",
                  )}
                >
                  <SelectValue placeholder={t("config.payloadReplace.roleSelectPlaceholder")} />
                </SelectTrigger>
                <SelectContent className="rounded-xl">
                  <SelectItem value="system">{t("config.payloadReplace.roleSystem")}</SelectItem>
                  <SelectItem value="developer">{t("config.payloadReplace.roleDeveloper")}</SelectItem>
                  <SelectItem value="user">{t("config.payloadReplace.roleUser")}</SelectItem>
                </SelectContent>
              </Select>
            </div>

            <div className="space-y-1">
              <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.scopeLabel")}</Label>
              <Select
                value={target.scope}
                onValueChange={(val) => patchTarget({ scope: val as "all" | "positions" })}
              >
                <SelectTrigger className="h-8 rounded-lg text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent className="rounded-xl">
                  <SelectItem value="all">{t("config.payloadReplace.scopeAll")}</SelectItem>
                  <SelectItem value="positions">{t("config.payloadReplace.scopePositions")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          {target.scope === "positions" ? (
            <div className="space-y-1.5">
              <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.positionsLabel")}</Label>
              <Input
                className={cn(
                  "h-8 rounded-lg font-mono text-xs",
                  (parsedPositions.values.length === 0 || parsedPositions.hasInvalid) &&
                    "border-rose-400 focus-visible:ring-rose-500/20",
                )}
                value={target.positionsText}
                placeholder={t("config.payloadReplace.positionsPlaceholder")}
                onChange={(e) => patchTarget({ positionsText: e.target.value })}
              />
              {parsedPositions.validNumbers.length > 0 ? (
                <div className="flex flex-wrap gap-1 pt-0.5">
                  {parsedPositions.validNumbers.map((pos, idx) => (
                    <Badge key={`${pos}-${idx}`} variant="outline" className="h-4.5 px-1.5 font-mono text-[10px]">
                      {t("config.payloadReplace.positionsChip", { pos })}
                    </Badge>
                  ))}
                </div>
              ) : null}
            </div>
          ) : null}

          <p className="text-[11px] leading-relaxed text-slate-400">{t("config.payloadReplace.roleHint")}</p>
        </div>
      ) : (
        <div className="space-y-2.5 rounded-xl border border-slate-200/70 bg-white/80 p-3 dark:border-slate-800 dark:bg-slate-950/50">
          <div className="flex items-center justify-between gap-2">
            <Label className="text-[11px] text-slate-500">{t("config.payloadReplace.pathsLabel")}</Label>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="h-6.5 gap-1 rounded-md px-2 text-[11px]"
              onClick={() => patchTarget({ paths: [...target.paths, createEmptyStringRow("")] })}
            >
              <Plus className="size-3" />
              {t("config.payloadReplace.addTargetPath")}
            </Button>
          </div>

          {target.paths.length > 0 ? (
            <div className="space-y-1.5">
              {target.paths.map((row, idx) => (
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
                    placeholder={t("config.payloadReplace.targetPathPlaceholder")}
                    onChange={(e) =>
                      patchTarget({
                        paths: target.paths.map((item, i) =>
                          i === idx ? { ...item, value: e.target.value } : item,
                        ),
                      })
                    }
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 shrink-0 rounded-lg text-rose-500 hover:text-rose-600"
                    title={t("common.delete")}
                    onClick={() => patchTarget({ paths: target.paths.filter((_, i) => i !== idx) })}
                  >
                    <Trash2 className="size-3.5" />
                  </Button>
                </div>
              ))}
            </div>
          ) : null}

          <p className="text-[11px] leading-relaxed text-slate-400">{t("config.payloadReplace.pathsHint")}</p>
        </div>
      )}
    </div>
  );
}

// ---------------------------------------------------------------- Replacements Section

function ReplacementsSection({
  replacements,
  onChange,
}: {
  replacements: PayloadReplacementDraft[];
  onChange: (next: PayloadReplacementDraft[]) => void;
}) {
  const { t } = useTranslation();

  const updateRow = (idx: number, patch: Partial<PayloadReplacementDraft>) => {
    onChange(replacements.map((item, i) => (i === idx ? { ...item, ...patch } : item)));
  };

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <Label className="text-xs font-medium">{t("config.payloadReplace.replacementsTitle")}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t("config.payloadReplace.replacementsHint")}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 rounded-lg text-xs"
            onClick={() => onChange([...replacements, createEmptyReplacement("literal")])}
          >
            <Plus className="size-3.5" />
            <span>{t("config.payloadReplace.addLiteral")}</span>
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-7 gap-1 rounded-lg text-xs"
            onClick={() => onChange([...replacements, createEmptyReplacement("regex")])}
          >
            <Plus className="size-3.5" />
            <span>{t("config.payloadReplace.addRegex")}</span>
          </Button>
        </div>
      </div>

      {replacements.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t("config.payloadReplace.emptyReplacements")}
        </p>
      ) : (
        <div className="space-y-2">
          {replacements.map((row, idx) => {
            if (row.kind === "invalid") {
              return (
                <div
                  key={row.id}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-rose-300 bg-rose-50/70 p-2.5 text-xs dark:border-rose-900 dark:bg-rose-950/30"
                >
                  <div className="min-w-0 flex-1 space-y-1">
                    <p className="text-[11px] text-rose-700 dark:text-rose-300">
                      #{idx + 1} · {t("config.payloadReplace.invalidReplacementNotice")}
                    </p>
                    <pre className="overflow-x-auto rounded bg-white/80 px-2 py-1 font-mono text-[10px] text-slate-600 dark:bg-slate-950 dark:text-slate-300">
                      {JSON.stringify(row.raw)}
                    </pre>
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-7 rounded-lg text-[11px]"
                      onClick={() => updateRow(idx, { kind: "literal", source: "", replacement: "", raw: undefined })}
                    >
                      {t("config.payloadReplace.convertToLiteral")}
                    </Button>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-7 rounded-lg text-[11px]"
                      onClick={() => updateRow(idx, { kind: "regex", source: "", replacement: "", raw: undefined })}
                    >
                      {t("config.payloadReplace.convertToRegex")}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className="size-7 rounded-lg text-rose-500 hover:text-rose-600"
                      title={t("common.delete")}
                      onClick={() => onChange(replacements.filter((_, i) => i !== idx))}
                    >
                      <Trash2 className="size-3.5" />
                    </Button>
                  </div>
                </div>
              );
            }

            const multiline = row.source.includes("\n") || row.replacement.includes("\n");
            const sourceEmpty = row.source === "";

            return (
              <div
                key={row.id}
                className="flex flex-col gap-1.5 rounded-xl border border-slate-200/70 bg-white/80 p-2 sm:flex-row sm:items-start dark:border-slate-800 dark:bg-slate-950/50"
              >
                <div className="flex items-center gap-1.5 sm:pt-0.5">
                  <span className="w-5 shrink-0 text-center font-mono text-[10px] text-slate-400">
                    {idx + 1}
                  </span>
                  <Select
                    value={row.kind}
                    onValueChange={(val) => updateRow(idx, { kind: val as "literal" | "regex" })}
                  >
                    <SelectTrigger className="h-8 w-24 shrink-0 rounded-lg text-[11px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent className="rounded-xl">
                      <SelectItem value="literal">{t("config.payloadReplace.kindLiteral")}</SelectItem>
                      <SelectItem value="regex">{t("config.payloadReplace.kindRegex")}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <div className="flex min-w-0 flex-1 flex-col gap-1.5 sm:flex-row sm:items-center">
                  {multiline ? (
                    <Textarea
                      rows={2}
                      className={cn(
                        "min-h-14 flex-1 resize-y rounded-lg font-mono text-xs",
                        sourceEmpty && "border-rose-400 focus-visible:ring-rose-500/20",
                      )}
                      value={row.source}
                      placeholder={
                        row.kind === "regex"
                          ? t("config.payloadReplace.regexPatternPlaceholder")
                          : t("config.payloadReplace.literalSourcePlaceholder")
                      }
                      onChange={(e) => updateRow(idx, { source: e.target.value })}
                    />
                  ) : (
                    <Input
                      className={cn(
                        "h-8 flex-1 rounded-lg font-mono text-xs",
                        sourceEmpty && "border-rose-400 focus-visible:ring-rose-500/20",
                      )}
                      value={row.source}
                      placeholder={
                        row.kind === "regex"
                          ? t("config.payloadReplace.regexPatternPlaceholder")
                          : t("config.payloadReplace.literalSourcePlaceholder")
                      }
                      onChange={(e) => updateRow(idx, { source: e.target.value })}
                    />
                  )}
                  <ArrowRight className="hidden size-3.5 shrink-0 text-slate-400 sm:block" />
                  {multiline ? (
                    <Textarea
                      rows={2}
                      className="min-h-14 flex-1 resize-y rounded-lg font-mono text-xs"
                      value={row.replacement}
                      placeholder={t("config.payloadReplace.replacementPlaceholder")}
                      onChange={(e) => updateRow(idx, { replacement: e.target.value })}
                    />
                  ) : (
                    <Input
                      className="h-8 flex-1 rounded-lg font-mono text-xs"
                      value={row.replacement}
                      placeholder={t("config.payloadReplace.replacementPlaceholder")}
                      onChange={(e) => updateRow(idx, { replacement: e.target.value })}
                    />
                  )}
                </div>

                <div className="flex shrink-0 items-center justify-end gap-0.5 sm:pt-0.5">
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
                    disabled={idx === 0}
                    title={t("config.payloadReplace.moveUp")}
                    onClick={() => onChange(moveItem(replacements, idx, idx - 1))}
                  >
                    <ArrowUp className="size-3.5" />
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 rounded-lg text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
                    disabled={idx === replacements.length - 1}
                    title={t("config.payloadReplace.moveDown")}
                    onClick={() => onChange(moveItem(replacements, idx, idx + 1))}
                  >
                    <ArrowDown className="size-3.5" />
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-7 rounded-lg text-rose-500 hover:text-rose-600"
                    title={t("common.delete")}
                    onClick={() => onChange(replacements.filter((_, i) => i !== idx))}
                  >
                    <Trash2 className="size-3.5" />
                  </Button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
