import { useCallback, useEffect, useRef, useState } from "react";
import type { ReservationStatus } from "./api";

const WEEKDAYS = ["日", "月", "火", "水", "木", "金", "土"];

const pad = (n: number) => String(n).padStart(2, "0");

export const fmtTime = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
export const fmtDate = (d: Date) => `${d.getMonth() + 1}/${d.getDate()}(${WEEKDAYS[d.getDay()]})`;
export const fmtDateTime = (d: Date) => `${fmtDate(d)} ${fmtTime(d)}`;
export const fmtRange = (s: string, e: string) => {
  const a = new Date(s);
  const b = new Date(e);
  return `${fmtDate(a)} ${fmtTime(a)}–${fmtTime(b)}`;
};
export const fmtMinutes = (s: string, e: string) => `${Math.round((+new Date(e) - +new Date(s)) / 60000)}分`;

export function fmtSize(bytes: number): string {
  if (bytes >= 1e9) return `${(bytes / 1e9).toFixed(2)} GB`;
  if (bytes >= 1e6) return `${(bytes / 1e6).toFixed(1)} MB`;
  if (bytes >= 1e3) return `${(bytes / 1e3).toFixed(0)} KB`;
  return `${bytes} B`;
}

export const STATUS_LABEL: Record<ReservationStatus, string> = {
  scheduled: "予約中",
  recording: "録画中",
  done: "完了",
  failed: "失敗",
  cancelled: "取消",
};

// 番組表の1日は 4:00 から翌 4:00 まで。
export const DAY_START_HOUR = 4;

export function broadcastDay(now: Date): Date {
  const d = new Date(now);
  if (d.getHours() < DAY_START_HOUR) d.setDate(d.getDate() - 1);
  d.setHours(DAY_START_HOUR, 0, 0, 0);
  return d;
}

export function addDays(d: Date, n: number): Date {
  const r = new Date(d);
  r.setDate(r.getDate() + n);
  return r;
}

/**
 * Calls `f` when the user comes back to the page: the tab becomes visible,
 * the window gets focus, the network comes back, or the page is restored
 * from the back/forward cache. Timers do not run while a tab is in the
 * background or the PC sleeps, so state that depends on the time must be
 * refreshed here.
 */
export function useOnResume(f: () => void) {
  const ref = useRef(f);
  ref.current = f;
  useEffect(() => {
    const onVisible = () => {
      if (document.visibilityState === "visible") ref.current();
    };
    const onShow = (e: PageTransitionEvent) => {
      if (e.persisted) ref.current();
    };
    document.addEventListener("visibilitychange", onVisible);
    addEventListener("focus", onVisible);
    addEventListener("online", onVisible);
    addEventListener("pageshow", onShow);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      removeEventListener("focus", onVisible);
      removeEventListener("online", onVisible);
      removeEventListener("pageshow", onShow);
    };
  }, []);
}

/** Current time, updated every `ms` and as soon as the user comes back. */
export function useNow(ms = 30_000): Date {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), ms);
    return () => clearInterval(t);
  }, [ms]);
  useOnResume(() => setNow(new Date()));
  return now;
}

const RETRY_MS = 5_000;

/**
 * Loads data with `load` now, whenever deps change, every `intervalMs`
 * (0: no polling) and when the user comes back to the page. A failed load is
 * retried after a few seconds. Returns the latest data, error and a reload
 * function.
 */
export function usePolling<T>(load: () => Promise<T>, deps: unknown[], intervalMs = 0) {
  const [data, setData] = useState<T | undefined>();
  const [error, setError] = useState<string | undefined>();
  const loadRef = useRef(load);
  loadRef.current = load;
  const seq = useRef(0);
  const retry = useRef<ReturnType<typeof setTimeout>>(undefined);
  const lastStart = useRef(0);

  const reload = useCallback(async () => {
    const n = ++seq.current;
    clearTimeout(retry.current);
    lastStart.current = Date.now();
    try {
      const v = await loadRef.current();
      if (n === seq.current) {
        setData(v);
        setError(undefined);
      }
    } catch (e) {
      if (n === seq.current) {
        setError(e instanceof Error ? e.message : String(e));
        // スリープ明けでネットワークがまだ戻っていないときなど
        retry.current = setTimeout(() => {
          if (n === seq.current) reload();
        }, RETRY_MS);
      }
    }
  }, []);

  useEffect(() => () => clearTimeout(retry.current), []);
  // 戻ってきたら最新にする（フォーカスのたびに連打しないよう 2 秒は空ける）
  useOnResume(() => {
    if (Date.now() - lastStart.current > 2_000) reload();
  });

  useEffect(() => {
    reload();
    if (!intervalMs) return;
    const t = setInterval(() => {
      if (document.visibilityState === "visible") reload();
    }, intervalMs);
    return () => clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, intervalMs, reload]);

  return { data, error, reload };
}
