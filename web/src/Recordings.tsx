import { api } from "./api";
import { fmtDateTime, fmtRange, fmtSize, STATUS_LABEL, usePolling } from "./util";

export function Recordings() {
  const { data, error } = usePolling(() => api.recordings(), [], 10_000);

  return (
    <div className="page">
      <div className="toolbar">
        <h2>録画</h2>
      </div>
      {error && <p className="error">{error}</p>}
      {data && data.length === 0 && <p className="muted">録画はまだありません。</p>}
      {data && data.length > 0 && (
        <table className="list">
          <thead>
            <tr>
              <th>状態</th>
              <th>放送</th>
              <th>局</th>
              <th>番組</th>
              <th className="num">サイズ</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {data.map((r) => (
              <tr key={r.id}>
                <td>
                  <span className={`status s-${r.status}`}>{STATUS_LABEL[r.status]}</span>
                </td>
                <td className="nowrap">
                  {r.program_start ? fmtRange(r.program_start, r.program_end) : fmtDateTime(new Date(r.started_at))}
                </td>
                <td className="nowrap">{r.channel_name}</td>
                <td>
                  {r.title || r.path}
                  {r.error && <div className="muted small">{r.error}</div>}
                </td>
                <td className="num nowrap">{r.file_exists ? fmtSize(r.size) : <span className="muted">ファイルなし</span>}</td>
                <td className="nowrap">
                  {r.file_exists && (
                    <a className="button small" href={api.recordingFileURL(r.id)} download>
                      ダウンロード
                    </a>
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
