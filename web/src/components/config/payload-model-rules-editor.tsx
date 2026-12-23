import { useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Check, ChevronDown, ChevronRight, Plus, SlidersHorizontal, Trash2 } from "lucide-react";
import { apiKeyProviders } from "@/api/management";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { ALL_KINDS, type Entry } from "@/components/providers/provider-tools";
import { cn } from "@/lib/utils";
import {
  PAYLOAD_FROM_PROTOCOLS,
  PAYLOAD_PROTOCOLS,
  countModelAdvancedConditions,
  createEmptyHeaderRow,
  createEmptyMatchRow,
  createEmptyModelRule,
  createEmptyStringRow,
  type MatchValueKind,
  type PayloadHeaderRowDraft,
  type PayloadMatchRowDraft,
  type PayloadModelRuleDraft,
  type PayloadStringRowDraft,
} from "@/components/config/payload-replace-model";

const ANY_SENTINEL = "__any__";

/** Shared model/protocol matcher editor used by every payload rule family. */
export function PayloadModelsEditor({
  models,
  onChange,
  tPrefix = "config.payloadRules",
}: {
  models: PayloadModelRuleDraft[];
  onChange: (next: PayloadModelRuleDraft[]) => void;
  tPrefix?: "config.payloadReplace" | "config.payloadRules";
}) {
  const { t } = useTranslation();
  const { options: providerOptions, loading: providerOptionsLoading } = useProviderEntryOptions();

  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <Label className="text-xs font-medium">{t(`${tPrefix}.modelsTitle`)}</Label>
          <p className="mt-0.5 text-[11px] leading-relaxed text-slate-400">
            {t(`${tPrefix}.modelsHint`)}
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
          <span>{t(`${tPrefix}.addModel`)}</span>
        </Button>
      </div>

      {models.length === 0 ? (
        <p className="rounded-lg border border-dashed border-rose-200 px-3 py-2.5 text-[11px] text-rose-500 dark:border-rose-900">
          {t(`${tPrefix}.emptyModels`)}
        </p>
      ) : (
        <div className="space-y-2">
          {models.map((model, idx) => (
            <ModelRuleRow
              key={model.id}
              model={model}
              providerOptions={providerOptions}
              providerOptionsLoading={providerOptionsLoading}
              tPrefix={tPrefix}
              onChange={(nextModel) => onChange(models.map((m, i) => (i === idx ? nextModel : m)))}
              onDelete={() => onChange(models.filter((_, i) => i !== idx))}
            />
          ))}
        </div>
      )}
    </div>
  );
}

interface ProviderEntryOption {
  name: string;
  kindLabelKey: string;
}

function useProviderEntryOptions(): { options: ProviderEntryOption[]; loading: boolean } {
  const overview = useQuery({
    queryKey: ["providers-overview"],
    queryFn: async (): Promise<Record<string, Entry[]>> => {
      const lists = await Promise.all(ALL_KINDS.map((kind) => apiKeyProviders.getList<Entry>(kind.id)));
      return Object.fromEntries(ALL_KINDS.map((kind, i) => [kind.id, lists[i]])) as Record<string, Entry[]>;
    },
    staleTime: 60_000,
  });
  const options = useMemo(() => {
    const data = overview.data ?? {};
    const seen = new Set<string>();
    const out: ProviderEntryOption[] = [];
    for (const kind of ALL_KINDS) {
      for (const entry of data[kind.id] ?? []) {
        const name = typeof entry?.name === "string" ? entry.name.trim() : "";
        if (!name) continue;
        const key = name.toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        out.push({ name, kindLabelKey: kind.labelKey });
      }
    }
    return out.sort((a, b) => a.name.localeCompare(b.name));
  }, [overview.data]);
  return { options, loading: overview.isLoading };
}

function ProviderEntryField({
  value,
  onChange,
  options,
  loading,
  tPrefix,
}: {
  value: string;
  onChange: (next: string) => void;
  options: ProviderEntryOption[];
  loading: boolean;
  tPrefix: "config.payloadReplace" | "config.payloadRules";
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const query = value.trim().toLowerCase();
  const filtered = useMemo(() => {
    if (!query) return options;
    return options.filter((option) => {
      const kindLabel = t(`providers.kind.${option.kindLabelKey}`).toLowerCase();
      return option.name.toLowerCase().includes(query) || kindLabel.includes(query);
    });
  }, [options, query, t]);
  const active = filtered.length > 0 ? Math.min(activeIndex, filtered.length - 1) : -1;
  const emptyText = loading
    ? t("common.loading")
    : options.length === 0
      ? t(`${tPrefix}.providerNoEntries`)
      : t(`${tPrefix}.providerNoMatches`);

  const choose = (name: string) => {
    onChange(name);
    setOpen(false);
    setActiveIndex(0);
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setActiveIndex(0);
      }}
    >
      <PopoverAnchor asChild>
        <div className="relative">
          <Input
            ref={inputRef}
            role="combobox"
            aria-expanded={open}
            aria-autocomplete="list"
            className="h-8 rounded-lg pr-8 font-mono text-xs"
            value={value}
            placeholder={t(`${tPrefix}.providerPlaceholder`)}
            onChange={(e) => {
              onChange(e.target.value);
              setActiveIndex(0);
              setOpen(true);
            }}
            onFocus={() => setOpen(true)}
            onClick={() => setOpen(true)}
            onBlur={() => setOpen(false)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                setOpen(false);
                return;
              }
              if (e.key === "ArrowDown") {
                e.preventDefault();
                if (!open) {
                  setOpen(true);
                  return;
                }
                setActiveIndex((idx) =>
                  filtered.length === 0 ? 0 : (Math.min(idx, filtered.length - 1) + 1) % filtered.length,
                );
                return;
              }
              if (e.key === "ArrowUp") {
                e.preventDefault();
                setActiveIndex((idx) =>
                  filtered.length === 0
                    ? 0
                    : (Math.min(idx, filtered.length - 1) - 1 + filtered.length) % filtered.length,
                );
                return;
              }
              if (e.key === "Enter" && open && active >= 0) {
                const option = filtered[active];
                if (option) {
                  e.preventDefault();
                  choose(option.name);
                }
              }
            }}
          />
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="absolute top-1/2 right-1 size-6 -translate-y-1/2 rounded-md text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
            title={t(`${tPrefix}.providerPickTitle`)}
            aria-label={t(`${tPrefix}.providerPickTitle`)}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              const next = !open;
              setOpen(next);
              if (next) inputRef.current?.focus();
            }}
          >
            <ChevronDown className={cn("size-3.5 transition-transform", open && "rotate-180")} />
          </Button>
        </div>
      </PopoverAnchor>
      <PopoverContent
        align="start"
        className="w-72 p-1"
        onOpenAutoFocus={(e) => e.preventDefault()}
        onCloseAutoFocus={(e) => e.preventDefault()}
      >
        {filtered.length > 0 ? (
          <div className="max-h-60 overflow-y-auto" role="listbox">
            {filtered.map((option, index) => {
              const selected = option.name.toLowerCase() === query;
              return (
                <button
                  key={`${option.kindLabelKey}:${option.name}`}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  className={cn(
                    "flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors",
                    index === active ? "bg-slate-100 dark:bg-slate-800" : "hover:bg-slate-100 dark:hover:bg-slate-800",
                  )}
                  onMouseDown={(e) => e.preventDefault()}
                  onMouseEnter={() => setActiveIndex(index)}
                  onClick={() => choose(option.name)}
                >
                  <span className="truncate font-mono">{option.name}</span>
                  <span className="ml-auto shrink-0 text-[10px] text-slate-400">
                    {t(`providers.kind.${option.kindLabelKey}`)}
                  </span>
                  {selected ? <Check className="size-3.5 shrink-0 text-emerald-500" /> : null}
                </button>
              );
            })}
          </div>
        ) : (
          <p className="px-2 py-3 text-center text-[11px] leading-relaxed text-slate-400">{emptyText}</p>
        )}
      </PopoverContent>
    </Popover>
  );
}

function ModelRuleRow({
  model,
  providerOptions,
  providerOptionsLoading,
  onChange,
  onDelete,
  tPrefix,
}: {
  model: PayloadModelRuleDraft;
  providerOptions: ProviderEntryOption[];
  providerOptionsLoading: boolean;
  onChange: (next: PayloadModelRuleDraft) => void;
  onDelete: () => void;
  tPrefix: "config.payloadReplace" | "config.payloadRules";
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
      <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-[1fr_1fr_10rem_9rem_auto] sm:items-end">
        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t(`${tPrefix}.modelNameLabel`)}</Label>
          <Input
            className={cn(
              "h-8 rounded-lg font-mono text-xs",
              model.name.trim() === "" && "border-rose-400 focus-visible:ring-rose-500/20",
            )}
            value={model.name}
            placeholder={t(`${tPrefix}.modelNamePlaceholder`)}
            onChange={(e) => onChange({ ...model, name: e.target.value })}
          />
        </div>

        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t(`${tPrefix}.providerLabel`)}</Label>
          <ProviderEntryField
            value={model.provider}
            onChange={(provider) => onChange({ ...model, provider })}
            options={providerOptions}
            loading={providerOptionsLoading}
            tPrefix={tPrefix}
          />
        </div>

        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t(`${tPrefix}.protocolLabel`)}</Label>
          <Select
            value={model.protocol.trim() || ANY_SENTINEL}
            onValueChange={(val) => onChange({ ...model, protocol: val === ANY_SENTINEL ? "" : val })}
          >
            <SelectTrigger className="h-8 rounded-lg font-mono text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent className="rounded-xl">
              <SelectItem value={ANY_SENTINEL}>{t(`${tPrefix}.anyProtocol`)}</SelectItem>
              {protocolOptions.map((p) => (
                <SelectItem key={p} value={p} className="font-mono text-xs">
                  {p}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        <div className="space-y-1">
          <Label className="text-[11px] text-slate-500">{t(`${tPrefix}.fromProtocolLabel`)}</Label>
          <Select
            value={model.fromProtocol.trim() || ANY_SENTINEL}
            onValueChange={(val) => onChange({ ...model, fromProtocol: val === ANY_SENTINEL ? "" : val })}
          >
            <SelectTrigger className="h-8 rounded-lg font-mono text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent className="rounded-xl">
              <SelectItem value={ANY_SENTINEL}>{t(`${tPrefix}.anyFromProtocol`)}</SelectItem>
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

      <p className="mt-1.5 text-[10px] leading-relaxed text-slate-400">{t(`${tPrefix}.protocolHint`)}</p>
      <p className="mt-0.5 text-[10px] leading-relaxed text-slate-400">{t(`${tPrefix}.providerHint`)}</p>

      {/* Collapsible Advanced Conditions */}
      <div className="mt-2.5 border-t border-slate-100 pt-2 dark:border-slate-800/80">
        <button
          type="button"
          onClick={() => setShowAdvanced((v) => !v)}
          aria-expanded={showAdvanced}
          className="flex cursor-pointer items-center gap-1.5 text-[11px] font-medium text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200"
        >
          <SlidersHorizontal className="size-3" />
          <span>{t(`${tPrefix}.advancedConditions`)}</span>
          {condCount > 0 ? (
            <Badge variant="secondary" className="h-4 px-1.5 font-mono text-[10px]">
              {t(`${tPrefix}.advancedConditionsCount`, { count: condCount })}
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
              tPrefix={tPrefix}
              onChange={(headers) => onChange({ ...model, headers })}
            />
            <MatchRowsEditor
              label={t(`${tPrefix}.matchLabel`)}
              hint={t(`${tPrefix}.matchHint`)}
              rows={model.match}
              tPrefix={tPrefix}
              onChange={(match) => onChange({ ...model, match })}
            />
            <MatchRowsEditor
              label={t(`${tPrefix}.notMatchLabel`)}
              hint={t(`${tPrefix}.notMatchHint`)}
              rows={model.notMatch}
              tPrefix={tPrefix}
              onChange={(notMatch) => onChange({ ...model, notMatch })}
            />
            <PathListEditor
              label={t(`${tPrefix}.existLabel`)}
              addLabel={t(`${tPrefix}.addPathCondition`)}
              placeholder={t(`${tPrefix}.existPathPlaceholder`)}
              rows={model.exist}
              onChange={(exist) => onChange({ ...model, exist })}
            />
            <PathListEditor
              label={t(`${tPrefix}.notExistLabel`)}
              addLabel={t(`${tPrefix}.addPathCondition`)}
              placeholder={t(`${tPrefix}.notExistPathPlaceholder`)}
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
  tPrefix,
}: {
  rows: PayloadHeaderRowDraft[];
  onChange: (next: PayloadHeaderRowDraft[]) => void;
  tPrefix: "config.payloadReplace" | "config.payloadRules";
}) {
  const { t } = useTranslation();

  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <div>
          <p className="text-[11px] font-medium text-slate-700 dark:text-slate-300">
            {t(`${tPrefix}.headersLabel`)}
          </p>
          <p className="text-[10px] text-slate-400">{t(`${tPrefix}.headersHint`)}</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-6.5 gap-1 rounded-md px-2 text-[11px]"
          onClick={() => onChange([...rows, createEmptyHeaderRow()])}
        >
          <Plus className="size-3" />
          {t(`${tPrefix}.addHeader`)}
        </Button>
      </div>
      {rows.length > 0 ? (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="flex items-center gap-1.5">
              <Input
                className="h-7.5 flex-1 rounded-lg font-mono text-xs"
                value={row.key}
                placeholder={t(`${tPrefix}.headerKeyPlaceholder`)}
                onChange={(e) =>
                  onChange(rows.map((item, i) => (i === idx ? { ...item, key: e.target.value } : item)))
                }
              />
              <Input
                className="h-7.5 flex-1 rounded-lg font-mono text-xs"
                value={row.value}
                placeholder={t(`${tPrefix}.headerValuePlaceholder`)}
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
  tPrefix,
}: {
  label: string;
  hint: string;
  rows: PayloadMatchRowDraft[];
  onChange: (next: PayloadMatchRowDraft[]) => void;
  tPrefix: "config.payloadReplace" | "config.payloadRules";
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
          {t(`${tPrefix}.addCondition`)}
        </Button>
      </div>
      {rows.length > 0 ? (
        <div className="space-y-1.5">
          {rows.map((row, idx) => (
            <div key={row.id} className="grid grid-cols-1 gap-1.5 sm:grid-cols-[1fr_6.5rem_1fr_auto] sm:items-center">
              <Input
                className="h-7.5 rounded-lg font-mono text-xs"
                value={row.path}
                placeholder={t(`${tPrefix}.jsonPathPlaceholder`)}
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
                  <SelectItem value="string">{t(`${tPrefix}.valueKindString`)}</SelectItem>
                  <SelectItem value="number">{t(`${tPrefix}.valueKindNumber`)}</SelectItem>
                  <SelectItem value="boolean">{t(`${tPrefix}.valueKindBoolean`)}</SelectItem>
                  <SelectItem value="null">{t(`${tPrefix}.valueKindNull`)}</SelectItem>
                  <SelectItem value="json">{t(`${tPrefix}.valueKindJson`)}</SelectItem>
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
                      ? t(`${tPrefix}.valuePlaceholderNumber`)
                      : row.kind === "json"
                        ? t(`${tPrefix}.valuePlaceholderJson`)
                        : t(`${tPrefix}.valuePlaceholderString`)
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
