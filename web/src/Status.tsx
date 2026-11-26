import { useState } from "react";
import { api, type BroadcastType, type SystemStatus } from "./api";
import { fmtDateTime, fmtSize, usePolling } from "./util";

const EPG_STATUS: Record<string, string> = { running: "実行中", done: "成功", partial: "一部失敗", failed: "失敗" };

export function Status() {
  const tuners = usePolling(() => api.tuners(), [], 5_000);
  const epg = usePolling(() => api.epg(), [], 5_000);
  const channels = usePolling(() => api.channels(), []);
  const system = usePolling(() => api.system(), [], 30_000);
  const [msg, setMsg] = useState<string>();

  const updateEpg = async () => {
    try {
      await api.epgUpdate();
      setMsg("番組表の取得を開始しました。録画が優先されるため、録画中は時間がかかることがあります。");
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    }
    epg.reload();
  };

  const toggle = async (id: number, enabled: boolean) => {
    await api.setChannelEnabled(id, enabled).catch((e: Error) => setMsg(e.message));
    channels.reload();
  };

  // 同じ種別の中で id を1つ上（-1）/下（+1）に動かし、並び全体を保存する
  const move = async (bt: BroadcastType, id: number, dir: -1 | 1) => {
    const ids = (channels.data ?? []).filter((c) => c.type === bt).map((c) => c.id);
    const i = ids.indexOf(id);
    const j = i + dir;
    if (i < 0 || j < 0 || j >= ids.length) return;
    [ids[i], ids[j]] = [ids[j], ids[i]];
    await api.setChannelOrder(ids).catch((e: Error) => setMsg(e.message));
    channels.reload();
  };

  const e = epg.data;
  const sys = system.data;
  return (
    <div className="page">
      <h2>チューナー</h2>
      {tuners.error && <p className="error">{tuners.error}</p>}
      <table className="list">
        <thead>
          <tr>
            <th>デバイス</th>
            <th>種別</th>
            <th>状態</th>
            <th>用途</th>
          </tr>
        </thead>
        <tbody>
          {tuners.data?.map((t) => (
            <tr key={t.device}>
              <td className="mono">{t.device}</td>
              <td>{t.types.join("/")}</td>
              <td>{t.busy ? <span className={`status ${t.priority === "record" ? "s-recording" : "s-scheduled"}`}>使用中</span> : <span className="muted">空き</span>}</td>
              <td>
                {t.label}
                {t.since && <span className="muted small"> （{fmtDateTime(new Date(t.since))}から）</span>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>

      <h2>録画先の空き容量</h2>
      {system.error && <p className="error">{system.error}</p>}
      {sys && <DiskInfo sys={sys} />}

      <h2>番組表の取得</h2>
      {epg.error && <p className="error">{epg.error}</p>}
      {e && (
        <dl className="kv">
          <dt>状態</dt>
          <dd>{e.running ? "取得中" : "待機中"}</dd>
          <dt>前回</dt>
          <dd>
            {e.last_job ? (
              <>
                {fmtDateTime(new Date(e.last_job.started_at))}　{EPG_STATUS[e.last_job.status] ?? e.last_job.status}
                {e.last_job.detail && <div className="muted small">{e.last_job.detail}</div>}
              </>
            ) : (
              "なし"
            )}
          </dd>
          <dt>次回</dt>
          <dd>{e.next_run ? fmtDateTime(new Date(e.next_run)) : "—"}</dd>
        </dl>
      )}
      <button onClick={updateEpg} disabled={e?.running}>
        今すぐ取得
      </button>
      {msg && <p className="muted">{msg}</p>}

      <h2>チャンネル</h2>
      <p className="muted small">チェックを外した局は番組表に表示されず、番組表の取得からも外れます。↑↓ で番組表での並び順を変えられます。</p>
      {channels.error && <p className="error">{channels.error}</p>}
      {(["GR", "BS", "CS"] as BroadcastType[]).map((bt) => {
        const list = channels.data?.filter((c) => c.type === bt) ?? [];
        if (list.length === 0) return null;
        return (
          <div key={bt} className="channels">
            <h3>{bt}</h3>
            {list.map((c, i) => (
              <div key={c.id} className="ch">
                <span className="order">
                  <button className="tiny" disabled={i === 0} onClick={() => move(bt, c.id, -1)} aria-label="上へ">
                    ↑
                  </button>
                  <button className="tiny" disabled={i === list.length - 1} onClick={() => move(bt, c.id, 1)} aria-label="下へ">
                    ↓
                  </button>
                </span>
                <label>
                  <input type="checkbox" checked={c.enabled} onChange={(ev) => toggle(c.id, ev.target.checked)} />
                  {c.name} <span className="muted small">{c.channel}・{c.service_id}</span>
                </label>
              </div>
            ))}
          </div>
        );
      })}
    </div>
  );
}

function DiskInfo({ sys }: { sys: SystemStatus }) {
  const { total, free, path } = sys.disk;
  const used = total - free;
  const afterRes = free - sys.reservations_need;
  const low = free < sys.min_free;
  const willBeLow = !low && sys.min_free > 0 && afterRes < sys.min_free;
  return (
    <div>
      <div className="meter" title={`${fmtSize(used)} / ${fmtSize(total)}`}>
        <div className={`meter-fill${low ? " low" : ""}`} style={{ width: `${(used / total) * 100}%` }} />
        {sys.reservations_need > 0 && (
          <div
            className="meter-planned"
            style={{ left: `${(used / total) * 100}%`, width: `${(Math.min(sys.reservations_need, free) / total) * 100}%` }}
          />
        )}
      </div>
      <dl className="kv">
        <dt>空き</dt>
        <dd>
          {fmtSize(free)} / {fmtSize(total)} <span className="muted small mono">{path}</span>
        </dd>
        <dt>予約分</dt>
        <dd>{sys.reservations_need > 0 ? `約 ${fmtSize(sys.reservations_need)}（予約中・録画中の残り時間からの見込み）` : "予約なし"}</dd>
        <dt>しきい値</dt>
        <dd>
          {sys.min_free > 0 ? `${fmtSize(sys.min_free)} 未満なら録画を始めない` : "確認しない"}
          {sys.stop_free > 0 && `、${fmtSize(sys.stop_free)} 未満で録画を止める`}
        </dd>
      </dl>
      {low && <div className="warn">空き容量が足りないため、新しい録画は始まりません。不要な録画を削除してください。</div>}
      {willBeLow && <div className="warn">予約をすべて録ると空き容量がしきい値を下回り、後の録画が始まらない見込みです。</div>}
    </div>
  );
}
