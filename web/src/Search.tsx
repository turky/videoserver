import { useEffect, useRef, useState } from "react";
import {
  api,
  searchHash,
  type BroadcastType,
  type ProgramKey,
  type RuleInput,
  type SearchParams,
  type SearchResponse,
  type SearchResult,
} from "./api";
import { GENRE_CLASS } from "./Guide";
import { ProgramDialog } from "./ProgramDialog";
import { fmtDateTime, fmtRange, STATUS_LABEL } from "./util";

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

// #/search?...&rule=3 は、キーワード録画 3 の条件の編集
const readRuleId = () => Number(new URLSearchParams(location.hash.split("?")[1] ?? "").get("rule")) || undefined;

type RuleSettings = { name: string; enabled: boolean; skip_duplicates: boolean };

const ruleInput = (p: SearchParams, r: RuleSettings): RuleInput => ({
  ...r,
  keyword: p.q.trim(),
  tags: p.tags,
  genre: p.genre,
  type: p.type,
  extended: p.ext,
});

const skippedNote = (n: number) => (n > 0 ? `、再放送 ${n} 件は除外` : "");

const REBROADCAST_STATUS: Record<string, string> = {
  "": "この前の放送",
  scheduled: "予約中",
  recording: "録画中",
  done: "録画済み",
};

const rebroadcastTitle = (r: NonNullable<SearchResult["rebroadcast_of"]>) =>
  `${fmtDateTime(new Date(r.start))} ${r.channel_name} の放送（${REBROADCAST_STATUS[r.status] ?? r.status}）と同じ回です`;

export function Search() {
  const [params, setParams] = useState<SearchParams>(readHash);
  const [text, setText] = useState(params.q);
  const [res, setRes] = useState<SearchResponse>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<ProgramKey | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  // 編集中のキーワード録画
  const [ruleId, setRuleId] = useState(readRuleId);
  const [rule, setRule] = useState<RuleSettings>();
  const [ruleMsg, setRuleMsg] = useState<string>();
  const [ruleBusy, setRuleBusy] = useState(false);

  useEffect(() => {
    if (!ruleId) return;
    api.rules().then(
      (rs) => {
        const r = rs.find((x) => x.id === ruleId);
        if (r) setRule({ name: r.name, enabled: r.enabled, skip_duplicates: r.skip_duplicates });
        else setRuleId(undefined);
      },
      (e: Error) => setError(e.message),
    );
  }, [ruleId]);

  const update = (p: Partial<SearchParams>) => setParams((prev) => ({ ...prev, ...p }));

  // 入力が止まってから検索する
  useEffect(() => {
    if (text === params.q) return;
    const t = setTimeout(() => update({ q: text }), 300);
    return () => clearTimeout(t);
  }, [text, params.q]);

  useEffect(() => {
    history.replaceState(null, "", searchHash(params, ruleId));
    let stale = false;
    setLoading(true);
    api.search({ ...params, dup: true }).then(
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
  }, [params, reloadKey, ruleId]);

  // キーワード録画の編集中で重複を避けるなら、再放送は予約されない行として薄く出す
  const skipping = ruleId !== undefined && rule?.skip_duplicates === true;

  useEffect(() => inputRef.current?.focus(), []);

  const toggleTag = (t: string) =>
    update({ tags: params.tags.includes(t) ? params.tags.filter((x) => x !== t) : [...params.tags, t] });
  const hasCondition = params.q.trim() !== "" || params.tags.length > 0 || params.genre !== "";
  // 除外の語だけでは、ほとんどの番組に合ってしまうので登録できない
  const ruleable = text.split(/[\s　]+/).some((t) => t !== "" && !/^[-－]/.test(t)) || params.tags.length > 0 || params.genre !== "";

  const saveRule = async () => {
    setRuleBusy(true);
    setRuleMsg(undefined);
    setError(undefined);
    try {
      // 入力中（検索前）のキーワードも含める
      const p = { ...params, q: text };
      if (ruleId && rule) {
        const r = await api.updateRule(ruleId, ruleInput(p, rule));
        setRule({ name: r.rule.name, enabled: r.rule.enabled, skip_duplicates: r.rule.skip_duplicates });
        setRuleMsg(
          `「${r.rule.name}」を更新しました（予約 ${r.result.added} 件追加・${r.result.removed} 件取消${skippedNote(r.result.skipped)}）`,
        );
      } else {
        const r = await api.createRule(ruleInput(p, { name: "", enabled: true, skip_duplicates: true }));
        setRuleId(r.rule.id);
        setRule({ name: r.rule.name, enabled: r.rule.enabled, skip_duplicates: r.rule.skip_duplicates });
        setRuleMsg(`キーワード録画「${r.rule.name}」を登録しました（${r.result.added} 件を予約${skippedNote(r.result.skipped)}）`);
      }
      update({ q: text });
      setReloadKey((n) => n + 1);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setRuleBusy(false);
    }
  };
  const leaveRule = () => {
    setRuleId(undefined);
    setRule(undefined);
    setRuleMsg(undefined);
  };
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
        {!ruleId && hasCondition && (
          <button className="primary small" disabled={ruleBusy || !ruleable} onClick={saveRule} title="条件に合う番組を自動で予約します">
            この条件でキーワード録画
          </button>
        )}
      </div>

      {ruleId && rule && (
        <div className="rule-edit">
          <span>
            キーワード録画を編集中:
          </span>
          <input
            type="text"
            value={rule.name}
            placeholder="名前（空ならキーワードから）"
            onChange={(e) => setRule({ ...rule, name: e.target.value })}
          />
          <label className="small">
            <input type="checkbox" checked={rule.enabled} onChange={(e) => setRule({ ...rule, enabled: e.target.checked })} /> 有効
          </label>
          <label className="small" title="タイトルと概要が同じ番組は、最初の放送だけ予約します。録画済みの回の再放送も予約しません">
            <input
              type="checkbox"
              checked={rule.skip_duplicates}
              onChange={(e) => setRule({ ...rule, skip_duplicates: e.target.checked })}
            />{" "}
            再放送の重複を避ける
          </label>
          <button className="primary small" disabled={ruleBusy || !ruleable} onClick={saveRule}>
            この条件で更新
          </button>
          <a className="small" href="#/rules">
            一覧へ
          </a>
          <a
            href="#"
            className="small muted"
            onClick={(e) => {
              e.preventDefault();
              leaveRule();
            }}
          >
            編集をやめる
          </a>
          <span className="muted small">
            下の検索結果が、この条件で予約される番組です{rule.skip_duplicates && "（再放送の重複は除きます）"}。
          </span>
        </div>
      )}
      {ruleMsg && (
        <p className="notice">
          {ruleMsg} <a href="#/rules">キーワード録画の一覧</a>
        </p>
      )}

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
                    <tr
                      key={`${p.network_id}-${p.service_id}-${p.event_id}`}
                      className={`clickable${skipping && p.rebroadcast_of && !p.reservation ? " skipped" : ""}`}
                      onClick={() => setSelected(p)}
                    >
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
                            {p.reservation.rule_id ? <span className="auto" title="キーワード録画による予約">自動</span> : null}
                          </span>
                        )}
                        {p.rebroadcast_of && (
                          <span className="rebroadcast" title={rebroadcastTitle(p.rebroadcast_of)}>
                            再放送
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
