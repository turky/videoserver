import { useEffect, useRef, useState } from "react";
import { api, type BroadcastType, type ProgramKey, type ProgramSummary } from "./api";
import { ProgramDialog } from "./ProgramDialog";
import { addDays, broadcastDay, fmtDate, useNow, usePolling } from "./util";

const PX_PER_MIN = 3; // 1時間 = 180px
const DAYS = 8;
const TYPES: BroadcastType[] = ["GR", "BS"];
const TYPE_LABEL: Record<BroadcastType, string> = { GR: "地デジ", BS: "BS", CS: "CS" };

export const GENRE_CLASS: Record<string, string> = {
  "ニュース／報道": "g-news",
  スポーツ: "g-sports",
  "情報／ワイドショー": "g-info",
  ドラマ: "g-drama",
  音楽: "g-music",
  バラエティ: "g-variety",
  映画: "g-movie",
  "アニメ／特撮": "g-anime",
  "ドキュメンタリー／教養": "g-docu",
  "劇場／公演": "g-stage",
  "趣味／教育": "g-hobby",
  福祉: "g-welfare",
};

export function Guide() {
  const now = useNow();
  const today = broadcastDay(now);
  const [type, setType] = useState<BroadcastType>("GR");
  const [dayOffset, setDayOffset] = useState(0);
  const [selected, setSelected] = useState<ProgramKey | null>(null);

  const from = addDays(today, dayOffset);
  const to = addDays(from, 1);
  const { data, error, reload } = usePolling(() => api.guide(type, from, to), [type, from.getTime()], 60_000);
  const guide = data && new Date(data.from).getTime() === from.getTime() ? data : undefined;
  // サブチャンネルなど、その日に番組のない局は列を出さない
  const channels = guide?.channels.filter((c) => c.programs.length > 0) ?? [];
  const hidden = (guide?.channels.length ?? 0) - channels.length;

  const scrollRef = useRef<HTMLDivElement>(null);
  const scrolledFor = useRef("");
  // 今日を開いたら現在時刻の少し前までスクロールする
  useEffect(() => {
    const key = `${type}/${dayOffset}`;
    const el = scrollRef.current;
    if (!guide || !el || scrolledFor.current === key) return;
    scrolledFor.current = key;
    const min = dayOffset === 0 ? (Date.now() - from.getTime()) / 60000 - 30 : 0;
    el.scrollTop = Math.max(0, min * PX_PER_MIN);
  });

  const hours = Array.from({ length: 24 }, (_, i) => (i + from.getHours()) % 24);
  const nowTop = (now.getTime() - from.getTime()) / 60000;

  return (
    <div className="guide">
      <div className="toolbar">
        <div className="seg">
          {TYPES.map((t) => (
            <button key={t} className={t === type ? "on" : ""} onClick={() => setType(t)}>
              {TYPE_LABEL[t]}
            </button>
          ))}
        </div>
        <div className="seg">
          {Array.from({ length: DAYS }, (_, i) => (
            <button key={i} className={i === dayOffset ? "on" : ""} onClick={() => setDayOffset(i)}>
              {i === 0 ? "今日" : fmtDate(addDays(today, i))}
            </button>
          ))}
        </div>
        {hidden > 0 && <span className="muted small">番組のない {hidden} 局は非表示</span>}
        {error && guide && <span className="error">更新に失敗しました: {error}</span>}
      </div>

      <div className="grid-scroll" ref={scrollRef}>
        {!guide ? (
          error ? (
            <p className="pad">
              <span className="error">番組表を読み込めませんでした: {error}</span>{" "}
              <button className="small" onClick={reload}>
                再読み込み
              </button>
            </p>
          ) : (
            <p className="muted pad">読み込み中…</p>
          )
        ) : channels.length === 0 ? (
          <p className="muted pad">
            {guide.channels.length === 0
              ? "表示する局がありません。設定・状態でチャンネルを有効にしてください。"
              : "この日の番組データがありません。番組表の取得を待つか、設定・状態から今すぐ取得してください。"}
          </p>
        ) : (
          <div className="grid" style={{ gridTemplateColumns: `3rem repeat(${channels.length}, var(--col-w))` }}>
            <div className="corner" />
            {channels.map((c) => (
              <div key={c.id} className="ch-head" title={`${c.channel} / sid ${c.service_id}`}>
                {c.name}
              </div>
            ))}

            <div className="time-axis" style={{ height: 24 * 60 * PX_PER_MIN }}>
              {hours.map((h, i) => (
                <div key={i} className={`hour h${h % 6 === 0 ? "6" : ""}`} style={{ height: 60 * PX_PER_MIN }}>
                  {h}
                </div>
              ))}
            </div>
            {channels.map((c) => (
              <div key={c.id} className="col" style={{ height: 24 * 60 * PX_PER_MIN }}>
                {c.programs.map((p) => (
                  <ProgramCell key={p.event_id} p={p} from={from} now={now} onClick={() => setSelected(p)} />
                ))}
                {nowTop > 0 && nowTop < 24 * 60 && <div className="now-line" style={{ top: nowTop * PX_PER_MIN }} />}
              </div>
            ))}
          </div>
        )}
      </div>

      {selected && <ProgramDialog k={selected} onClose={() => setSelected(null)} onChanged={reload} />}
    </div>
  );
}

function ProgramCell({ p, from, now, onClick }: { p: ProgramSummary; from: Date; now: Date; onClick: () => void }) {
  const s = new Date(p.start);
  const e = new Date(p.end);
  const top = Math.max(0, (s.getTime() - from.getTime()) / 60000);
  const bottom = Math.min(24 * 60, (e.getTime() - from.getTime()) / 60000);
  if (bottom <= top) return null;
  const cls = ["prog", GENRE_CLASS[p.genre] ?? "g-other"];
  if (e <= now) cls.push("past");
  const r = p.reservation;
  if (r) cls.push(r.status === "recording" ? "rec" : "reserved");
  if (r?.conflict) cls.push("conflict");
  return (
    <button
      className={cls.join(" ")}
      style={{ top: top * PX_PER_MIN, height: (bottom - top) * PX_PER_MIN }}
      onClick={onClick}
      title={p.title}
    >
      <span>
        <span className="min">{String(s.getMinutes()).padStart(2, "0")}</span>
        {r && <span className="badge">{r.status === "recording" ? "録画中" : r.conflict ? "競合" : "予約"}</span>}
        <span className="title">{p.title}</span>
      </span>
    </button>
  );
}
