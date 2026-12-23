// Types and fetch helpers for the videoserver JSON API (internal/api).

export type BroadcastType = "GR" | "BS" | "CS";
export type ReservationStatus = "scheduled" | "recording" | "done" | "failed" | "cancelled";

export interface ProgramKey {
  network_id: number;
  service_id: number;
  event_id: number;
}

export interface Channel {
  id: number;
  type: BroadcastType;
  channel: string;
  network_id: number;
  transport_stream_id: number;
  service_id: number;
  name: string;
  enabled: boolean;
}

export interface ReservationRef {
  id: number;
  status: ReservationStatus;
  conflict: boolean;
  rule_id?: number; // キーワード録画による予約
}

export interface ProgramSummary extends ProgramKey {
  start: string;
  end: string;
  title: string;
  genre: string;
  reservation: ReservationRef | null;
}

export interface SearchResult extends ProgramSummary {
  plain_title: string;
  detail: string;
  tags: string[];
  genres: string[];
  type: BroadcastType;
  channel_name: string;
  // 同じ回の前の放送（dup を付けて検索したとき）。キーワード録画の「再放送の重複を避ける」では予約しない
  rebroadcast_of: { start: string; channel_name: string; status: ReservationStatus | "" } | null;
}

export interface Facet {
  value: string;
  label?: string;
  count: number;
}

export interface SearchParams {
  q: string;
  tags: string[];
  genre: string;
  type: BroadcastType | "";
  ext: boolean;
  dup?: boolean; // 再放送かどうかも調べる（URL には入れない）
}

export interface SearchResponse {
  programs: SearchResult[];
  total: number;
  limit: number;
  tags: Facet[];
  genres: Facet[];
}

export interface Guide {
  from: string;
  to: string;
  channels: (Channel & { programs: ProgramSummary[] })[];
}

export interface ProgramDetail extends ProgramKey {
  start: string;
  end: string;
  title: string;
  detail: string;
  extended: { description: string; item: string }[] | null;
  genre: string;
  categories: { large: string; middle: string }[] | null;
  video: string;
  free_ca: boolean;
  channel: Channel;
  reservation: ReservationRef | null;
}

export interface Reservation extends ProgramKey {
  id: number;
  type: BroadcastType;
  title: string;
  start: string;
  end: string;
  status: ReservationStatus;
  note: string;
  created_at: string;
  rule_id?: number;
}

export interface ReservationView extends Reservation {
  channel_name: string;
  rule_name?: string;
  conflicts: Reservation[];
}

// キーワード録画の条件（検索と同じ）
export interface RuleInput {
  name: string;
  keyword: string;
  tags: string[];
  genre: string;
  type: BroadcastType | "";
  extended: boolean;
  enabled: boolean;
  skip_duplicates: boolean; // 再放送の重複を避ける
}

export interface KeywordRule extends RuleInput {
  id: number;
  created_at: string;
  updated_at: string;
}

export interface RuleView extends KeywordRule {
  reserved: number;
  next: ReservationView | null;
}

export interface RuleResult {
  added: number;
  removed: number;
  skipped: number; // 再放送の重複として予約しなかった番組
}

export interface Recording {
  id: number;
  reservation_id: number;
  path: string;
  device: string;
  started_at: string;
  ended_at?: string;
  size: number;
  status: ReservationStatus;
  error: string;
  title: string;
  channel_name: string;
  program_start: string;
  program_end: string;
  file_exists: boolean; // TS
  mp4_exists: boolean;
  encode: {
    status: "" | "queued" | "running" | "done" | "failed" | "cancelled";
    path: string;
    size: number;
    error: string;
    encoded_at?: string;
  };
  encode_progress: number | null;
}

export interface TunerStatus {
  device: string;
  types: BroadcastType[];
  busy: boolean;
  priority?: string;
  label?: string;
  since?: string;
}

export interface EpgStatus {
  running: boolean;
  last_job: { started_at: string; ended_at: string | null; status: string; detail: string } | null;
  next_run?: string;
}

export interface MenuLink {
  label: string;
  url: string;
  new_tab: boolean;
}

export interface SystemStatus {
  disk: { path: string; total: number; free: number };
  min_free: number;
  stop_free: number;
  reservations_need: number;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

// API の URL は相対パス（"api/..."）。アプリが /videoserver/ のような
// サブパスに置かれても、ページの URL を基準に解決される。
async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    // 古い応答をブラウザのキャッシュから使わない（ページの復元時など）
    cache: "no-store",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) {
    let msg = res.statusText;
    try {
      msg = (await res.json()).error ?? msg;
    } catch {
      /* not JSON */
    }
    throw new ApiError(res.status, msg);
  }
  if (res.status === 204) return undefined as T;
  return res.json();
}

export const api = {
  guide: (type: BroadcastType, from: Date, to: Date) =>
    request<Guide>(
      "GET",
      `api/programs?type=${type}&from=${Math.floor(from.getTime() / 1000)}&to=${Math.floor(to.getTime() / 1000)}`,
    ),
  program: (k: ProgramKey) =>
    request<ProgramDetail>("GET", `api/programs/${k.network_id}/${k.service_id}/${k.event_id}`),
  reserve: (k: ProgramKey) =>
    request<ReservationView>("POST", "api/reservations", {
      network_id: k.network_id,
      service_id: k.service_id,
      event_id: k.event_id,
    }),
  cancel: (id: number) => request<void>("DELETE", `api/reservations/${id}`),
  reservations: (all: boolean) => request<ReservationView[]>("GET", `api/reservations?status=${all ? "all" : "active"}`),
  recordings: () => request<Recording[]>("GET", "api/recordings"),
  recordingFileURL: (id: number) => `api/recordings/${id}/file`,
  recordingMP4URL: (id: number, download = false) => `api/recordings/${id}/mp4${download ? "?download=1" : ""}`,
  encode: (id: number) => request<{ status: string }>("POST", `api/recordings/${id}/encode`),
  cancelEncode: (id: number) => request<void>("DELETE", `api/recordings/${id}/encode`),
  deleteRecording: (id: number, target: "ts" | "all") => request<void>("DELETE", `api/recordings/${id}?target=${target}`),
  channels: () => request<Channel[]>("GET", "api/channels?all=1"),
  setChannelEnabled: (id: number, enabled: boolean) => request<void>("PATCH", `api/channels/${id}`, { enabled }),
  setChannelOrder: (ids: number[]) => request<void>("PUT", "api/channels/order", { ids }),
  system: () => request<SystemStatus>("GET", "api/system"),
  search: (p: SearchParams) => {
    const q = new URLSearchParams();
    if (p.q) q.set("q", p.q);
    if (p.tags.length) q.set("tags", p.tags.join(","));
    if (p.genre) q.set("genre", p.genre);
    if (p.type) q.set("type", p.type);
    if (p.ext) q.set("ext", "1");
    if (p.dup) q.set("dup", "1");
    return request<SearchResponse>("GET", `api/search?${q}`);
  },
  rules: () => request<RuleView[]>("GET", "api/rules"),
  createRule: (r: RuleInput) => request<{ rule: KeywordRule; result: RuleResult }>("POST", "api/rules", r),
  updateRule: (id: number, r: RuleInput) => request<{ rule: KeywordRule; result: RuleResult }>("PUT", `api/rules/${id}`, r),
  deleteRule: (id: number) => request<{ result: RuleResult }>("DELETE", `api/rules/${id}`),
  ui: () => request<{ links: MenuLink[] }>("GET", "api/ui"),
  tuners: () => request<TunerStatus[]>("GET", "api/tuners"),
  epg: () => request<EpgStatus>("GET", "api/epg"),
  epgUpdate: () => request<{ status: string }>("POST", "api/epg/update"),
};

// 検索条件とキーワード録画の条件の変換
export const ruleToSearch = (r: RuleInput): SearchParams => ({
  q: r.keyword,
  tags: r.tags,
  genre: r.genre,
  type: r.type,
  ext: r.extended,
});

// 検索画面の URL（rule を付けると、そのキーワード録画の編集になる）
export function searchHash(p: SearchParams, rule?: number): string {
  const q = new URLSearchParams();
  if (p.q) q.set("q", p.q);
  if (p.tags.length) q.set("tags", p.tags.join(","));
  if (p.genre) q.set("genre", p.genre);
  if (p.type) q.set("type", p.type);
  if (p.ext) q.set("ext", "1");
  if (rule) q.set("rule", String(rule));
  const s = q.toString();
  return `#/search${s ? `?${s}` : ""}`;
}
