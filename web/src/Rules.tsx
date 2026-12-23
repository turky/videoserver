import { useState } from "react";
import { api, ruleToSearch, searchHash, type RuleView } from "./api";
import { fmtRange, usePolling } from "./util";

const TYPE_LABEL: Record<string, string> = { GR: "地デジ", BS: "BS", CS: "CS" };

function Condition({ r }: { r: RuleView }) {
  return (
    <span className="rule-cond">
      {r.keyword && <span className="mono">{r.keyword}</span>}
      {r.tags.map((t) => (
        <span key={t} className="mark on">
          {t}
        </span>
      ))}
      {r.genre && <span className="tag">{r.genre}</span>}
      {r.type && <span className="tag">{TYPE_LABEL[r.type] ?? r.type}</span>}
      {r.extended && <span className="muted small">番組詳細も</span>}
      {r.skip_duplicates && <span className="muted small">再放送を除く</span>}
    </span>
  );
}

export function Rules() {
  const { data, error, reload } = usePolling(() => api.rules(), [], 30_000);
  const [actionError, setActionError] = useState<string>();
  const [busy, setBusy] = useState<number>();

  const act = async (id: number, fn: () => Promise<unknown>) => {
    setBusy(id);
    setActionError(undefined);
    try {
      await fn();
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(undefined);
    }
    reload();
  };

  const toggle = (r: RuleView) =>
    act(r.id, () =>
      api.updateRule(r.id, {
        name: r.name,
        keyword: r.keyword,
        tags: r.tags,
        genre: r.genre,
        type: r.type,
        extended: r.extended,
        enabled: !r.enabled,
        skip_duplicates: r.skip_duplicates,
      }),
    );
  const remove = (r: RuleView) => {
    const msg =
      r.reserved > 0
        ? `「${r.name}」を削除します。このキーワード録画でまだ始まっていない予約も取り消されます（録画中のものは続けます）。`
        : `「${r.name}」を削除します。`;
    if (confirm(msg)) act(r.id, () => api.deleteRule(r.id));
  };

  return (
    <div className="page wide">
      <div className="toolbar">
        <h2>キーワード録画</h2>
        <a className="button small" href="#/search">
          ＋ 検索して追加
        </a>
      </div>
      <p className="muted small">
        条件に合う番組を自動で予約します。番組表を取得するたびに新しい番組を探します。取り消した予約や録画済みの番組は、また予約しません。「再放送を除く」は、同じ回（タイトルと概要が同じ番組）を最初の放送だけ予約します。
      </p>
      {error && <p className="error">{error}</p>}
      {actionError && <p className="error">{actionError}</p>}
      {data && data.length === 0 && (
        <p className="muted">
          キーワード録画はありません。「検索」で条件を決めて「この条件でキーワード録画」を押すと追加できます。
        </p>
      )}
      {data && data.length > 0 && (
        <table className="list">
          <thead>
            <tr>
              <th>有効</th>
              <th>名前</th>
              <th>条件</th>
              <th>予約</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {data.map((r) => (
              <tr key={r.id} className={r.enabled ? "" : "disabled"}>
                <td>
                  <input type="checkbox" checked={r.enabled} disabled={busy === r.id} onChange={() => toggle(r)} />
                </td>
                <td>{r.name}</td>
                <td>
                  <Condition r={r} />
                </td>
                <td className="small">
                  {r.reserved > 0 ? (
                    <>
                      <a href="#/reservations">{r.reserved} 件</a>
                      {r.next && (
                        <div className="muted">
                          次: {fmtRange(r.next.start, r.next.end)} {r.next.channel_name}
                        </div>
                      )}
                    </>
                  ) : (
                    <span className="muted">なし</span>
                  )}
                </td>
                <td className="nowrap">
                  <a className="button small" href={searchHash(ruleToSearch(r), r.id)}>
                    編集
                  </a>{" "}
                  <button className="danger small" disabled={busy === r.id} onClick={() => remove(r)}>
                    削除
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
