import { useMemo, useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Boxes, ChevronDown, Clock3, Copy, FileKey, History, LoaderCircle, RefreshCw, Sparkles, Trophy } from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";

import { modelDetection } from "@/api/management";
import { errMessage } from "@/api/types";
import type {
  ModelDetectionCredential,
  ModelDetectionProtocol,
  ModelDetectionProgress,
  ModelDetectionRecord,
  ModelDetectionTarget,
} from "@/api/types";
import { KindPill } from "@/components/providers/kind-pill";
import { ALL_KINDS, KIND_ICONS } from "@/components/providers/provider-tools";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

const protocolOptions: Exclude<ModelDetectionProtocol, "auto">[] = [
  "responses",
  "chat_completions",
  "messages",
  "gemini",
];

const effortOptions = ["off", "minimal", "low", "medium", "high", "xhigh"] as const;
const historyPageSize = 30;
const targetSources = ["config", "credential"] as const;
const credentialFileCategory = "credential-files";

function groupBySource<T extends ModelDetectionCredential>(items: T[]) {
  const groups: Record<(typeof targetSources)[number], T[]> = { config: [], credential: [] };
  for (const item of items) {
    groups[item.source ?? "credential"].push(item);
  }
  return groups;
}

function formatProbability(probability?: number | null): string {
  return probability == null ? "—" : `${(probability * 100).toFixed(1)}%`;
}

function protocolTranslationKey(protocol: ModelDetectionProtocol): string {
  return `modelDetection.protocols.${protocol}`;
}

function formatDate(value: string): string {
  return new Date(value).toLocaleString();
}

function decisionTranslationKey(decision: string): string {
  if (["scored", "partial", "unscorable", "not_model"].includes(decision)) {
    return `modelDetection.decision.${decision}`;
  }
  return decision;
}

function TargetStatus({ disabled_provider, unpublished }: Pick<ModelDetectionTarget, "disabled_provider" | "unpublished">) {
  const { t } = useTranslation();
  if (!disabled_provider && !unpublished) return null;
  return <Badge variant="secondary">{t(disabled_provider ? "modelDetection.disabledProvider" : "modelDetection.unpublished")}</Badge>;
}

function DetectionModelSelector({ targets, selected, onSelect }: {
  targets: ModelDetectionTarget[];
  selected?: ModelDetectionTarget;
  onSelect: (id: string) => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [category, setCategory] = useState("all");
  const groups = useMemo(() => groupBySource(targets), [targets]);
  const byKind = useMemo(() => {
    const kinds = new Map<string, ModelDetectionTarget[]>();
    for (const target of groups.config) {
      const kind = target.kind ?? target.provider;
      const models = kinds.get(kind);
      if (models) models.push(target);
      else kinds.set(kind, [target]);
    }
    return kinds;
  }, [groups.config]);
  const categories = [
    { id: "all", label: t("providers.kind.all"), icon: Boxes, count: targets.length },
    ...ALL_KINDS.map((kind) => ({
      id: kind.id,
      label: t(`providers.kind.${kind.labelKey}`),
      icon: KIND_ICONS[kind.id] ?? Boxes,
      count: byKind.get(kind.id)?.length ?? 0,
    })),
    ...Array.from(byKind, ([id, models]) => ({ id, label: id, icon: Boxes, count: models.length }))
      .filter(({ id }) => !ALL_KINDS.some((kind) => kind.id === id)),
    { id: credentialFileCategory, label: t("modelDetection.source.credential"), icon: FileKey, count: groups.credential.length },
  ].filter(({ id, count }) => id === "all" || count > 0);
  const active = categories.some(({ id }) => id === category) ? category : "all";
  const visible = {
    config: active === "all" ? groups.config : byKind.get(active) ?? [],
    credential: active === "all" || active === credentialFileCategory ? groups.credential : [],
  };

  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor="model-detection-target">{t("modelDetection.selectModel")}</Label>
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button id="model-detection-target" variant="outline" className="h-auto min-h-9 w-full justify-between gap-3 px-3 py-2 font-normal">
            <span className="flex-1 truncate text-left">{selected?.id ?? t("modelDetection.selectModel")}</span>
            {selected ? <TargetStatus {...selected} /> : null}
            <ChevronDown data-icon="inline-end" />
          </Button>
        </PopoverTrigger>
        <PopoverContent className="w-[var(--radix-popover-trigger-width)] p-0" align="start">
          <Command>
            <CommandInput aria-label={t("modelDetection.searchModel")} placeholder={t("modelDetection.searchModel")} />
            <div role="group" aria-label={t("modelDetection.categories")} className="flex flex-wrap items-center gap-1.5 px-2 py-2">
              {categories.map(({ id, label, icon, count }) => (
                <KindPill key={id} active={active === id} onClick={() => setCategory(id)} icon={icon} label={label} count={count} />
              ))}
            </div>
            <CommandList className="max-h-[min(18rem,40vh)]">
              <CommandEmpty>{t("modelDetection.noModels")}</CommandEmpty>
              {targetSources.map((source) => visible[source].length > 0 ? (
                <CommandGroup key={source} heading={t(`modelDetection.source.${source}`)}>
                  {visible[source].map((target) => (
                    <CommandItem
                      key={target.id}
                      value={target.id}
                      keywords={[target.name, target.provider, target.model]}
                      data-checked={selected?.id === target.id}
                      onSelect={() => {
                        onSelect(target.id);
                        setOpen(false);
                      }}
                    >
                      <span className="min-w-0 flex-1 truncate" title={target.id}>{target.id}</span>
                      <TargetStatus {...target} />
                    </CommandItem>
                  ))}
                </CommandGroup>
              ) : null)}
            </CommandList>
          </Command>
        </PopoverContent>
      </Popover>
      {selected?.unpublished ? <p className="text-xs text-muted-foreground">{t("modelDetection.isolatedHint")}</p> : null}
    </div>
  );
}

const referenceKey = ["model-detection", "reference"] as const;

function ReferenceStatus() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { data, isLoading, isError } = useQuery({
    queryKey: referenceKey,
    queryFn: modelDetection.reference,
    refetchInterval: (query) => query.state.data?.checking ? 2_000 : 60_000,
  });
  const refresh = useMutation({
    mutationFn: modelDetection.refreshReference,
    onSuccess: ({ reference, updated }) => {
      queryClient.setQueryData(referenceKey, reference);
      toast.success(t(updated ? "modelDetection.referenceUpdated" : "modelDetection.referenceCurrent"));
    },
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: referenceKey });
      toast.error(t("modelDetection.referenceFailed"));
    },
  });
  const checking = refresh.isPending || data?.checking;

  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2 pt-1 text-xs text-muted-foreground" aria-live="polite">
      {isLoading ? <Skeleton className="h-4 w-48" /> : isError ? (
        <span>{t("modelDetection.referenceUnavailable")}</span>
      ) : (
        <>
          <span>{data?.built_at ? t("modelDetection.referenceBuilt", { time: formatDate(data.built_at) }) : t("modelDetection.referenceEmpty")}</span>
          {data?.checked_at ? <span>{t("modelDetection.referenceChecked", { time: formatDate(data.checked_at) })}</span> : null}
          {data?.failed && !checking ? (
            <span className="text-destructive">{t(data.built_at ? "modelDetection.referenceRetained" : "modelDetection.referenceFailed")}</span>
          ) : null}
        </>
      )}
      <Button variant="outline" size="sm" disabled={isLoading || checking} onClick={() => refresh.mutate()}>
        {checking ? <LoaderCircle data-icon="inline-start" className="animate-spin" /> : <RefreshCw data-icon="inline-start" />}
        {t(checking ? "modelDetection.referenceChecking" : "modelDetection.referenceCheck")}
      </Button>
    </div>
  );
}
export function ModelDetectionPage() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [activeTab, setActiveTab] = useState("run");
  const [selectedTargetId, setSelectedTargetId] = useState("");
  const [manual, setManual] = useState(false);
  const [credentialId, setCredentialId] = useState("");
  const [manualModel, setManualModel] = useState("");
  const [liveSamples, setLiveSamples] = useState<ModelDetectionProgress[]>([]);
  const [analyzing, setAnalyzing] = useState(false);
  const [protocol, setProtocol] = useState<ModelDetectionProtocol>("auto");
  const [count, setCount] = useState("3");
  const [parallel, setParallel] = useState("3");
  const [stream, setStream] = useState(true);
  const [effort, setEffort] = useState("off");
  const [selectedHistoryId, setSelectedHistoryId] = useState("");

  const targetsQuery = useQuery({
    queryKey: ["model-detection", "targets"],
    queryFn: modelDetection.targets,
  });
  const targets = targetsQuery.data?.targets ?? [];
  const credentials = targetsQuery.data?.credentials ?? [];
  const credentialsBySource = groupBySource(credentials);
  const selectedTarget = targets.find((target) => target.id === selectedTargetId);
  const selectedCredential = credentials.find((credential) => credential.auth_id === credentialId);
  const inferredProtocol = manual ? selectedCredential?.protocol : selectedTarget?.protocol;
  const canRun = manual ? selectedCredential && manualModel.trim() : selectedTarget;

  const historyQuery = useInfiniteQuery({
    queryKey: ["model-detection", "runs"],
    queryFn: ({ pageParam }) => modelDetection.runs(historyPageSize, pageParam),
    initialPageParam: 0,
    getNextPageParam: (page, _pages, offset) => page.has_more ? offset + page.runs.length : undefined,
    enabled: activeTab === "history",
  });
  const historyRuns = useMemo(
    () => {
      const runs = historyQuery.data?.pages.flatMap((page) => page.runs) ?? [];
      return [...new Map(runs.map((run) => [run.id, run])).values()];
    },
    [historyQuery.data?.pages],
  );
  const selectedHistoryIdValue = selectedHistoryId || historyRuns[0]?.id || "";
  const historyDetailQuery = useQuery({
    queryKey: ["model-detection", "run", selectedHistoryIdValue],
    queryFn: () => modelDetection.runDetail(selectedHistoryIdValue),
    enabled: activeTab === "history" && selectedHistoryIdValue !== "",
  });

  const runMutation = useMutation({
    mutationFn: (payload: Parameters<typeof modelDetection.run>[0]) => modelDetection.run(payload, (event) => {
      if (event.phase === "analyzing") setAnalyzing(true);
      else setLiveSamples((samples) => {
        const updated = [...samples];
        updated[event.index] = event;
        return updated;
      });
    }),
    onSuccess: (record) => {
      queryClient.setQueryData(["model-detection", "run", record.id], record);
      void queryClient.invalidateQueries({ queryKey: ["model-detection", "runs"] });
    },
    onSettled: () => void queryClient.invalidateQueries({ queryKey: referenceKey }),
  });

  const submitDetection = () => {
    if (!canRun) return;
    setLiveSamples([]);
    setAnalyzing(false);
    runMutation.mutate({
      ...(manual ? { auth_id: credentialId, model: manualModel.trim() } : { target_id: selectedTargetId }),
      protocol,
      count: Number(count),
      parallel: Number(parallel),
      stream,
      effort,
    });
  };

  const copyAnswer = async (answer: string) => {
    try {
      await navigator.clipboard.writeText(answer);
      toast.success(t("modelDetection.copiedAnswer"));
    } catch {
      toast.error(t("common.error"));
    }
  };

  return (
    <div className="flex flex-col gap-5 p-4 md:p-6">
      <div className="flex flex-col gap-1">
        <h1 className="text-2xl font-semibold tracking-tight">{t("modelDetection.title")}</h1>
        <p className="text-sm text-muted-foreground">{t("modelDetection.subtitle")}</p>
        <ReferenceStatus />
      </div>

      <Tabs value={activeTab} onValueChange={setActiveTab} className="flex flex-col gap-4">
        <TabsList variant="line" className="w-full justify-start">
          <TabsTrigger value="run" className="flex-none gap-2 px-3">
            <Sparkles data-icon="inline-start" />
            {t("modelDetection.runTab")}
          </TabsTrigger>
          <TabsTrigger value="history" className="flex-none gap-2 px-3">
            <History data-icon="inline-start" />
            {t("modelDetection.historyTab")}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="run" className="mt-0 flex flex-col gap-5">
          <Card>
            <CardHeader>
              <CardTitle>{t("modelDetection.target")}</CardTitle>
              <CardDescription>{t("modelDetection.protocolHint")}</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-6">
              {targetsQuery.isLoading ? (
                <div className="flex flex-col gap-3">
                  <Skeleton className="h-10 w-full" />
                  <Skeleton className="h-20 w-full" />
                </div>
              ) : targetsQuery.isError ? (
                <Alert variant="destructive">
                  <AlertTitle>{t("modelDetection.loadFailed")}</AlertTitle>
                  <AlertDescription>{errMessage(targetsQuery.error)}</AlertDescription>
                </Alert>
              ) : targets.length === 0 && credentials.length === 0 ? (
                <Alert>
                  <AlertTitle>{t("modelDetection.noTargets")}</AlertTitle>
                </Alert>
              ) : (
                <>
                  {credentials.length > 0 ? (
                    <div className="flex items-center justify-between gap-2">
                      <Label htmlFor="model-detection-manual">{t("modelDetection.manualModel")}</Label>
                      <Switch id="model-detection-manual" checked={manual} onCheckedChange={setManual} />
                    </div>
                  ) : null}
                  {manual ? (
                    <div className="grid gap-4 md:grid-cols-2">
                      <div className="flex flex-col gap-2">
                        <Label htmlFor="model-detection-credential">{t("modelDetection.credential")}</Label>
                        <Select value={credentialId} onValueChange={setCredentialId}>
                          <SelectTrigger id="model-detection-credential" className="w-full">
                            <SelectValue placeholder={t("modelDetection.credential")} />
                          </SelectTrigger>
                          <SelectContent>
                            {targetSources.map((source) => credentialsBySource[source].length > 0 ? (
                              <SelectGroup key={source}>
                                <SelectLabel>{t(`modelDetection.source.${source}`)}</SelectLabel>
                                {credentialsBySource[source].map((credential) => (
                                  <SelectItem key={credential.auth_id} value={credential.auth_id}>
                                    {credential.name} · {credential.auth_id} <TargetStatus {...credential} />
                                  </SelectItem>
                                ))}
                              </SelectGroup>
                            ) : null)}
                          </SelectContent>
                        </Select>
                      </div>
                      <div className="flex flex-col gap-2">
                        <Label htmlFor="model-detection-model-id">{t("modelDetection.upstreamModel")}</Label>
                        <Input id="model-detection-model-id" value={manualModel} onChange={(event) => setManualModel(event.target.value)} />
                        <p className="text-xs text-muted-foreground">{t("modelDetection.isolatedHint")}</p>
                      </div>
                    </div>
                  ) : (
                    <DetectionModelSelector targets={targets} selected={selectedTarget} onSelect={setSelectedTargetId} />
                  )}

                  <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="model-detection-protocol">{t("modelDetection.protocol")}</Label>
                      <Select value={protocol} onValueChange={(value) => setProtocol(value as ModelDetectionProtocol)}>
                        <SelectTrigger id="model-detection-protocol">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            <SelectItem value="auto">{t(protocolTranslationKey("auto"))}</SelectItem>
                            {protocolOptions.map((option) => (
                              <SelectItem key={option} value={option}>{t(protocolTranslationKey(option))}</SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                      <p className="text-xs text-muted-foreground">
                        {protocol === "auto" ? (
                          inferredProtocol ? <>{t("modelDetection.protocolAutoBadge")} · {t(protocolTranslationKey(inferredProtocol))}</> : null
                        ) : t("modelDetection.protocolManualBadge")}
                      </p>
                    </div>

                    <div className="flex flex-col gap-2">
                      <Label htmlFor="model-detection-count">{t("modelDetection.challengeCount")}</Label>
                      <Select value={count} onValueChange={(value) => {
                        setCount(value);
                        setParallel((current) => String(Math.min(Number(current), Number(value))));
                      }}>
                        <SelectTrigger id="model-detection-count">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {[1, 2, 3].map((value) => <SelectItem key={value} value={String(value)}>{value}</SelectItem>)}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>

                    <div className="flex flex-col gap-2">
                      <Label htmlFor="model-detection-parallel">{t("modelDetection.parallel")}</Label>
                      <Select value={parallel} onValueChange={setParallel}>
                        <SelectTrigger id="model-detection-parallel">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {Array.from({ length: Number(count) }, (_, index) => index + 1).map((value) => (
                              <SelectItem key={value} value={String(value)}>{value}</SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>

                    <div className="flex flex-col gap-2">
                      <Label htmlFor="model-detection-effort">{t("modelDetection.effort")}</Label>
                      <Select value={effort} onValueChange={setEffort}>
                        <SelectTrigger id="model-detection-effort">
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectGroup>
                            {effortOptions.map((value) => (
                              <SelectItem key={value} value={value}>
                                {value === "off" ? t("modelDetection.effortOff") : value}
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        </SelectContent>
                      </Select>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border bg-muted/20 p-4">
                    <div className="flex items-center gap-3">
                      <Switch id="model-detection-stream" checked={stream} onCheckedChange={setStream} />
                      <div className="flex flex-col gap-0.5">
                        <Label htmlFor="model-detection-stream">{t("modelDetection.streaming")}</Label>
                        <p className="text-xs text-muted-foreground">{t("modelDetection.streamingHint")}</p>
                      </div>
                    </div>
                    <p className="text-xs text-muted-foreground">{t("modelDetection.countHint")}</p>
                  </div>

                  {runMutation.isError ? (
                    <Alert variant="destructive">
                      <AlertTitle>{t("modelDetection.runFailed")}</AlertTitle>
                      <AlertDescription>{errMessage(runMutation.error)}</AlertDescription>
                    </Alert>
                  ) : null}

                  <div className="flex justify-end">
                    <Button onClick={submitDetection} disabled={!canRun || runMutation.isPending}>
                      {runMutation.isPending ? <LoaderCircle data-icon="inline-start" className="animate-spin" /> : <Sparkles data-icon="inline-start" />}
                      {runMutation.isPending ? t("modelDetection.running") : t("modelDetection.start")}
                    </Button>
                  </div>
                </>
              )}
            </CardContent>
          </Card>
          {runMutation.isPending ? (
            <Card>
              <CardHeader>
                <CardTitle>{t("modelDetection.liveProgress")}</CardTitle>
                <CardDescription role="status">{t(analyzing ? "modelDetection.progress.analyzing" : "modelDetection.running")}</CardDescription>
              </CardHeader>
              <CardContent>
                <ul className="flex flex-col gap-2">
                  {liveSamples.map((sample) => (
                    <li key={sample.index} className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-sm">
                      <span>{t("modelDetection.sample", { index: sample.index + 1 })}</span>
                      <span className="flex items-center gap-2">
                        <span className="tabular-nums text-muted-foreground">{sample.count} / {sample.expected_count}</span>
                        <Badge variant={sample.phase === "failed" ? "destructive" : "secondary"}>{t(`modelDetection.progress.${sample.phase}`)}</Badge>
                      </span>
                    </li>
                  ))}
                </ul>
              </CardContent>
            </Card>
          ) : null}

          {runMutation.data ? <DetectionResult key={runMutation.data.id} record={runMutation.data} onCopy={copyAnswer} /> : null}
        </TabsContent>

        <TabsContent value="history" className="mt-0 grid gap-4 xl:grid-cols-[minmax(18rem,0.75fr)_minmax(0,1.5fr)]">
          <Card className="min-w-0">
            <CardHeader>
              <CardTitle>{t("modelDetection.history")}</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-2">
              {historyQuery.isLoading ? (
                <div className="flex flex-col gap-2">
                  <Skeleton className="h-16 w-full" />
                  <Skeleton className="h-16 w-full" />
                </div>
              ) : historyQuery.isLoadingError ? (
                <Alert variant="destructive">
                  <AlertTitle>{t("modelDetection.loadFailed")}</AlertTitle>
                  <AlertDescription>{errMessage(historyQuery.error)}</AlertDescription>
                </Alert>
              ) : historyRuns.length === 0 ? (
                <div className="rounded-xl border border-dashed p-6 text-center">
                  <p className="font-medium">{t("modelDetection.emptyHistory")}</p>
                  <p className="mt-1 text-sm text-muted-foreground">{t("modelDetection.emptyHistoryHint")}</p>
                </div>
              ) : (
                <>
                  {historyRuns.map((run) => (
                    <button
                      type="button"
                      key={run.id}
                      onClick={() => setSelectedHistoryId(run.id)}
                      aria-pressed={selectedHistoryIdValue === run.id}
                      className={`flex flex-col gap-1 rounded-xl border p-3 text-left transition-colors hover:bg-muted/50 ${selectedHistoryIdValue === run.id ? "border-primary bg-muted/40" : ""}`}
                    >
                      <span className="flex items-center justify-between gap-2">
                        <span className="min-w-0 truncate font-medium">{run.name} / {run.model}</span>
                        <Badge variant={run.decision ? "secondary" : "destructive"}>
                          {run.decision ? t(decisionTranslationKey(run.decision)) : t("modelDetection.failed")}
                        </Badge>
                      </span>
                      <span className="flex items-center gap-1 text-xs text-muted-foreground">
                        <Clock3 className="size-3" /> {formatDate(run.created_at)}
                      </span>
                      {run.prediction_name ? <span className="text-xs text-muted-foreground">{run.prediction_name}</span> : null}
                    </button>
                  ))}
                  {historyQuery.isFetchNextPageError ? (
                    <Alert variant="destructive">
                      <AlertTitle>{t("modelDetection.loadFailed")}</AlertTitle>
                      <AlertDescription>{errMessage(historyQuery.error)}</AlertDescription>
                    </Alert>
                  ) : null}
                  {historyQuery.hasNextPage ? (
                    <Button variant="outline" disabled={historyQuery.isFetching} onClick={() => void historyQuery.fetchNextPage()}>
                      {historyQuery.isFetchingNextPage ? t("common.loading") : t("modelDetection.loadMore")}
                    </Button>
                  ) : null}
                </>
              )}
            </CardContent>
          </Card>

          {selectedHistoryIdValue ? (
            <div className="min-w-0">
              {historyDetailQuery.isLoading ? (
                <Card>
                  <CardContent className="flex flex-col gap-3 pt-6">
                    <Skeleton className="h-20 w-full" />
                    <Skeleton className="h-48 w-full" />
                  </CardContent>
                </Card>
              ) : historyDetailQuery.data ? (
                <DetectionResult key={historyDetailQuery.data.id} record={historyDetailQuery.data} onCopy={copyAnswer} />
              ) : historyDetailQuery.isError ? (
                <Alert variant="destructive">
                  <AlertTitle>{t("modelDetection.loadFailed")}</AlertTitle>
                  <AlertDescription>{errMessage(historyDetailQuery.error)}</AlertDescription>
                </Alert>
              ) : null}
            </div>
          ) : null}
        </TabsContent>
      </Tabs>
    </div>
  );
}

function DetectionResult({ record, onCopy }: { record: ModelDetectionRecord; onCopy: (answer: string) => void }) {
  const { t } = useTranslation();
  const [showAllCandidates, setShowAllCandidates] = useState(false);
  const analysis = record.analysis;
  const results = analysis?.results ?? [];
  const visibleResults = showAllCandidates ? results : results.slice(0, 10);

  return (
    <Card>
      <CardHeader className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex flex-col gap-1">
          <CardTitle className="flex items-center gap-2">
            <Trophy className="size-4 text-amber-500" />
            {t("modelDetection.latestResult")}
          </CardTitle>
          <CardDescription>{record.target.name} / {record.target.model} · {formatDate(record.created_at)}</CardDescription>
        </div>
        {analysis ? <Badge variant="secondary">{t(decisionTranslationKey(analysis.decision))}</Badge> : null}
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        {analysis && results.length > 0 ? (
          <>
            <div className="grid gap-3 rounded-2xl border bg-muted/20 p-4 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center">
              <div className="flex min-w-0 flex-col gap-1">
                <span className="text-xs text-muted-foreground">{t("modelDetection.prediction")}</span>
                <span className="truncate text-xl font-semibold">{analysis.prediction_name || analysis.prediction}</span>
                {analysis.family_prediction_name ? <span className="text-sm text-muted-foreground">{analysis.family_prediction_name}</span> : null}
              </div>
              <div className="sm:text-right">
                <span className="block text-xs text-muted-foreground">{t("modelDetection.confidence")}</span>
                <span className="text-2xl font-semibold tabular-nums">{formatProbability(analysis.probability)}</span>
              </div>
            </div>

            <div className="flex flex-col gap-2">
              <h3 className="text-sm font-semibold">{t("modelDetection.candidates")}</h3>
              <div className="overflow-hidden rounded-xl border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead className="w-12">#</TableHead>
                      <TableHead>{t("common.model")}</TableHead>
                      <TableHead className="hidden sm:table-cell">{t("modelDetection.modelFamily")}</TableHead>
                      <TableHead className="text-right">{t("modelDetection.score")}</TableHead>
                      <TableHead className="text-right">{t("modelDetection.confidence")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {visibleResults.map((result, index) => (
                      <TableRow key={`${result.model}-${index}`}>
                        <TableCell className="font-mono text-muted-foreground">{index + 1}</TableCell>
                        <TableCell className="font-medium">{result.display_name || result.model}</TableCell>
                        <TableCell className="hidden sm:table-cell text-muted-foreground">{result.family_name || result.family || "—"}</TableCell>
                        <TableCell className="text-right font-mono tabular-nums">{result.score.toFixed(3)}</TableCell>
                        <TableCell className="text-right font-mono tabular-nums">{formatProbability(result.probability)}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
              {results.length > 10 ? (
                <Button variant="outline" size="sm" className="self-start" aria-expanded={showAllCandidates} onClick={() => setShowAllCandidates(!showAllCandidates)}>
                  {showAllCandidates ? t("modelDetection.showFewerCandidates") : t("modelDetection.showAllCandidates", { count: results.length })}
                </Button>
              ) : null}
            </div>

            <p className="text-xs text-muted-foreground">{t("modelDetection.resultHint")}</p>
          </>
        ) : (
          <Alert variant={record.error ? "destructive" : "default"}>
            <AlertTitle>{t("modelDetection.noRanking")}</AlertTitle>
            {record.error ? <AlertDescription>{record.error}</AlertDescription> : null}
          </Alert>
        )}

        {analysis?.evidence?.label || analysis?.evidence?.reason ? (
          <Alert>
            <AlertTitle>{analysis.evidence.label || t("modelDetection.evidence")}</AlertTitle>
            {analysis.evidence.reason ? <AlertDescription>{analysis.evidence.reason}</AlertDescription> : null}
          </Alert>
        ) : null}

        <div className="flex flex-col gap-2">
          <h3 className="text-sm font-semibold">{t("modelDetection.samples")}</h3>
          {record.challenges.map((challenge, index) => {
            const sample = record.samples[index];
            const succeeded = sample?.state === "complete" || sample?.state === "truncated";
            return (
              <details key={challenge.id} className="group rounded-xl border">
                <summary className="flex cursor-pointer list-none items-center justify-between gap-3 px-4 py-3">
                  <span className="min-w-0 truncate font-medium">{t("modelDetection.sample", { index: index + 1 })}</span>
                  <span className="flex shrink-0 items-center gap-2">
                    <Badge variant={succeeded ? "secondary" : "destructive"}>
                      {succeeded ? t("modelDetection.success") : t(sample?.state === "cancelled" ? "modelDetection.canceled" : "modelDetection.failed")}
                    </Badge>
                    <ChevronDown className="size-4 text-muted-foreground transition-transform group-open:rotate-180" />
                  </span>
                </summary>
                <div className="flex flex-col gap-4 border-t p-4">
                  <div className="flex flex-col gap-2">
                    <span className="text-xs font-medium text-muted-foreground">{t("modelDetection.prompt")}</span>
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-muted p-3 text-xs leading-relaxed">{challenge.prompt}</pre>
                  </div>
                  <div className="flex flex-col gap-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-muted-foreground">{t("modelDetection.answer")}</span>
                      {sample?.raw_text ? (
                        <Button variant="ghost" size="sm" onClick={() => onCopy(sample.raw_text)}>
                          <Copy data-icon="inline-start" />{t("modelDetection.copyAnswer")}
                        </Button>
                      ) : null}
                    </div>
                    {sample?.raw_text ? (
                      <pre className="max-h-72 overflow-auto whitespace-pre-wrap rounded-lg bg-muted p-3 text-xs leading-relaxed">{sample.raw_text}</pre>
                    ) : (
                      <p className="rounded-lg bg-muted p-3 text-sm text-muted-foreground">{t("modelDetection.noAnswer")}</p>
                    )}
                    {sample?.error ? <p className="text-sm text-destructive">{sample.error}</p> : null}
                    <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                      <span>{t("modelDetection.expectedNumbers")}: {challenge.expected_count}</span>
                      {sample ? <span>{t("modelDetection.receivedNumbers")}: {sample.count}</span> : null}
                      {sample?.first_byte_ms !== null && sample?.first_byte_ms !== undefined ? <span>{t("modelDetection.firstByte")}: {sample.first_byte_ms} ms</span> : null}
                      {sample?.response_model ? <span>{t("modelDetection.responseModel")}: {sample.response_model}</span> : null}
                    </div>
                  </div>
                </div>
              </details>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t pt-3 text-xs text-muted-foreground">
          <span>{t("modelDetection.protocol")}: {t(protocolTranslationKey(record.options.protocol))}</span>
          <span>{t("modelDetection.challengeCount")}: {record.options.count}</span>
          <span>{t("modelDetection.parallel")}: {record.options.parallel}</span>
          <span>{t("modelDetection.streaming")}: {record.options.stream ? t("common.yes") : t("common.no")}</span>
          <span>{t("modelDetection.effort")}: {record.options.effort === "off" ? t("modelDetection.effortOff") : record.options.effort}</span>
        </div>
      </CardContent>
    </Card>
  );
}
