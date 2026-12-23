import { useState } from "react";
import { api } from "./api";
import { fmtRange, STATUS_LABEL, usePolling } from "./util";

export function Reservations() {
  const [all, setAll] = useState(false);
  const { data, error, reload } = usePolling(() => api.reservations(all), [all], 15_000);
  const [actionError, setActionError] = useState<string>();

  const cancel = async (id: number, recording: boolean) => {
    if (recording && !confirm("録画中です。停止しますか？")) return;
    try {
      setActionError(undefined);
      await api.cancel(id);
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    }
    reload();
  };

  const rows = all ? data?.slice().reverse() : data;

  return (
    <div className="page">
      <div className="toolbar">
        <h2>予約</h2>
        <label>
          <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} /> 終了・取消済みも表示
        </label>
      </div>
      {error && <p className="error">{error}</p>}
      {actionError && <p className="error">{actionError}</p>}
      {rows && rows.length === 0 && <p className="muted">予約はありません。番組表から番組をクリックして予約できます。</p>}
      {rows && rows.length > 0 && (
        <table className="list">
          <thead>
            <tr>
              <th>状態</th>
              <th>日時</th>
              <th>局</th>
              <th>番組</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id}>
                <td>
                  <span className={`status s-${r.status}`}>{STATUS_LABEL[r.status]}</span>
                </td>
                <td className="nowrap">{fmtRange(r.start, r.end)}</td>
                <td className="nowrap">{r.channel_name || `${r.type} ${r.service_id}`}</td>
                <td>
                  {r.title}
                  {r.conflicts.length > 0 && (
                    <div className="warn-inline">
                      チューナー不足: {r.conflicts.map((c) => c.title).join("、")} と重なっています
                    </div>
                  )}
                  {r.rule_id ? (
                    <div className="muted small">
                      キーワード録画: <a href="#/rules">{r.rule_name || `#${r.rule_id}`}</a>
                    </div>
                  ) : null}
                  {r.note && <div className="muted small">{r.note}</div>}
                </td>
                <td className="nowrap">
                  {(r.status === "scheduled" || r.status === "recording") && (
                    <button className="danger small" onClick={() => cancel(r.id, r.status === "recording")}>
                      {r.status === "recording" ? "停止" : "取消"}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
