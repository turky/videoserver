import { useEffect, useRef, useState } from "react";
import { api, type BroadcastType, type ProgramKey, type SearchParams, type SearchResponse } from "./api";
import { GENRE_CLASS } from "./Guide";
import { ProgramDialog } from "./ProgramDialog";
import { fmtRange, STATUS_LABEL } from "./util";

const TYPES: { value: BroadcastType | ""; label: string }[] = [
  { value: "", label: "すべて" },
  { value: "GR", label: "地デジ" },
  { value: "BS", label: "BS" },
];

// 条件は URL（#/search?q=...&tags=字,再）に入れて、再読み込みやブックマークで戻れるようにする
function readHash(): SearchParams {
  const q = new URLSearchParams(location.hash.split("?")[1] ?? "");
  return {
    q: q.get("q") ?? "",
    tags: (q.get("tags") ?? "").split(",").filter(Boolean),
    genre: q.get("genre") ?? "",
    type: (q.get("type") ?? "") as BroadcastType | "",
    ext: q.get("ext") === "1",
  };
}

function writeHash(p: SearchParams) {
  const q = new URLSearchParams();
  if (p.q) q.set("q", p.q);
  if (p.tags.length) q.set("tags", p.tags.join(","));
  if (p.genre) q.set("genre", p.genre);
  if (p.type) q.set("type", p.type);
  if (p.ext) q.set("ext", "1");
  const s = q.toString();
  history.replaceState(null, "", `#/search${s ? `?${s}` : ""}`);
}

export function Search() {
  const [params, setParams] = useState<SearchParams>(readHash);
  const [text, setText] = useState(params.q);
  const [res, setRes] = useState<SearchResponse>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<ProgramKey | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  const update = (p: Partial<SearchParams>) => setParams((prev) => ({ ...prev, ...p }));

  // 入力が止まってから検索する
  useEffect(() => {
    if (text === params.q) return;
    const t = setTimeout(() => update({ q: text }), 300);
    return () => clearTimeout(t);
  }, [text, params.q]);

  useEffect(() => {
    writeHash(params);
    let stale = false;
    setLoading(true);
    api.search(params).then(
      (r) => {
        if (stale) return;
        setRes(r);
        setError(undefined);
        setLoading(false);
      },
      (e: Error) => {
        if (stale) return;
        setError(e.message);
        setLoading(false);
      },
    );
    return () => {
      stale = true;
    };
  }, [params, reloadKey]);

  useEffect(() => inputRef.current?.focus(), []);

  const toggleTag = (t: string) =>
    update({ tags: params.tags.includes(t) ? params.tags.filter((x) => x !== t) : [...params.tags, t] });
  const hasCondition = params.q.trim() !== "" || params.tags.length > 0 || params.genre !== "";
  const clear = () => {
    setText("");
    setParams({ q: "", tags: [], genre: "", type: params.type, ext: params.ext });
  };

  return (
    <div className="page wide search">
      <div className="toolbar">
        <h2>番組検索</h2>
        <input
          ref={inputRef}
          type="search"
          className="search-box"
          placeholder="タイトル・概要（スペースで AND、-語 で除外）"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && update({ q: text })}
        />
        <div className="seg">
          {TYPES.map((t) => (
            <button key={t.value} className={t.value === params.type ? "on" : ""} onClick={() => update({ type: t.value })}>
              {t.label}
            </button>
          ))}
        </div>
        <label className="small">
          <input type="checkbox" checked={params.ext} onChange={(e) => update({ ext: e.target.checked })} /> 番組詳細（出演者など）も検索
        </label>
        {hasCondition && (
          <a
            href="#"
            className="small"
            onClick={(e) => {
              e.preventDefault();
              clear();
            }}
          >
            条件をクリア
          </a>
        )}
      </div>

      {res && (
        <div className="facets">
          <div className="facet-row">
            <span className="facet-name">タグ</span>
            {res.tags.length === 0 && <span className="muted small">なし</span>}
            {res.tags.map((f) => (
              <button
                key={f.value}
                className={`chip${params.tags.includes(f.value) ? " on" : ""}`}
                title={f.label}
                onClick={() => toggleTag(f.value)}
              >
                <b>{f.value}</b> {f.label !== f.value && f.label} <span className="count">{f.count}</span>
              </button>
            ))}
          </div>
          <div className="facet-row">
            <span className="facet-name">ジャンル</span>
            {res.genres.map((f) => (
              <button
                key={f.value}
                className={`chip ${GENRE_CLASS[f.value] ?? "g-other"}${params.genre === f.value ? " on" : ""}`}
                onClick={() => update({ genre: params.genre === f.value ? "" : f.value })}
              >
                {f.value} <span className="count">{f.count}</span>
              </button>
            ))}
          </div>
        </div>
      )}

      {error && <p className="error">{error}</p>}
      {!hasCondition ? (
        <p className="muted">キーワードを入れるか、タグ・ジャンルを選んでください。これから放送される番組（約1週間分）から探します。</p>
      ) : (
        res && (
          <>
            <p className="muted small result-count">
              {res.total} 件{res.total > res.limit && `（先頭の ${res.limit} 件を表示）`}
              {loading && " …"}
            </p>
            {res.programs.length > 0 && (
              <table className="list results">
                <thead>
                  <tr>
                    <th>放送</th>
                    <th>局</th>
                    <th>番組</th>
                    <th>ジャンル</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>
                  {res.programs.map((p) => (
                    <tr key={`${p.network_id}-${p.service_id}-${p.event_id}`} className="clickable" onClick={() => setSelected(p)}>
                      <td className="nowrap">{fmtRange(p.start, p.end)}</td>
                      <td className="nowrap">{p.channel_name}</td>
                      <td>
                        <div className="result-title">
                          {p.plain_title}
                          {p.tags.map((t) => (
                            <span key={t} className={`mark${params.tags.includes(t) ? " on" : ""}`}>
                              {t}
                            </span>
                          ))}
                        </div>
                        {p.detail && <div className="muted small clamp2">{p.detail}</div>}
                      </td>
                      <td className="nowrap small">{p.genres.join("、")}</td>
                      <td className="nowrap">
                        {p.reservation && (
                          <span className={`status s-${p.reservation.status}`}>
                            {p.reservation.conflict ? "競合" : STATUS_LABEL[p.reservation.status]}
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </>
        )
      )}
      {selected && <ProgramDialog k={selected} onClose={() => setSelected(null)} onChanged={() => setReloadKey((n) => n + 1)} />}
    </div>
  );
}
