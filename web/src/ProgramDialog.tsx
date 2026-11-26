import { useEffect, useRef, useState } from "react";
import { api, type ProgramDetail, type ProgramKey, type Reservation } from "./api";
import { fmtMinutes, fmtRange, STATUS_LABEL } from "./util";

export function ProgramDialog({ k, onClose, onChanged }: { k: ProgramKey; onClose: () => void; onChanged: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const [p, setP] = useState<ProgramDetail>();
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [conflicts, setConflicts] = useState<Reservation[]>([]);

  const load = () =>
    api.program(k).then(setP, (e: Error) => setError(e.message));

  useEffect(() => {
    ref.current?.showModal();
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [k.network_id, k.service_id, k.event_id]);

  const act = async (fn: () => Promise<void>) => {
    setBusy(true);
    setError(undefined);
    try {
      await fn();
      await load();
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const reserve = () =>
    act(async () => {
      const r = await api.reserve(k);
      setConflicts(r.conflicts);
    });
  const cancel = (id: number) =>
    act(async () => {
      await api.cancel(id);
      setConflicts([]);
    });

  const ended = p ? new Date(p.end) <= new Date() : false;
  const r = p?.reservation;

  return (
    <dialog ref={ref} className="dialog" onClose={onClose} onClick={(e) => e.target === ref.current && ref.current?.close()}>
      {!p ? (
        <div className="dialog-body">{error ? <p className="error">{error}</p> : <p className="muted">読み込み中…</p>}</div>
      ) : (
        <div className="dialog-body">
          <div className="muted">
            {p.channel.name} ・ {fmtRange(p.start, p.end)}（{fmtMinutes(p.start, p.end)}）
          </div>
          <h2>{p.title}</h2>
          <div className="tags">
            {(p.categories ?? []).map((c, i) => (
              <span key={i} className="tag">
                {c.large}
                {c.middle && ` / ${c.middle}`}
              </span>
            ))}
            {p.video && <span className="tag">{p.video}</span>}
            {p.free_ca && <span className="tag">有料</span>}
          </div>
          {p.detail && <p className="detail">{p.detail}</p>}
          {(p.extended ?? []).length > 0 && (
            <dl className="ext">
              {p.extended!.map((x, i) => (
                <div key={i}>
                  <dt>{x.description}</dt>
                  <dd>{x.item}</dd>
                </div>
              ))}
            </dl>
          )}

          {conflicts.length > 0 && (
            <div className="warn">
              チューナーが足りません。次の予約と時間が重なっています:
              <ul>
                {conflicts.map((c) => (
                  <li key={c.id}>
                    {fmtRange(c.start, c.end)} {c.title}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {r?.conflict && conflicts.length === 0 && <div className="warn">この予約はほかの予約と重なっていて、チューナーが足りません。</div>}
          {error && <p className="error">{error}</p>}

          <div className="actions">
            {r ? (
              <>
                <span className={`status s-${r.status}`}>{STATUS_LABEL[r.status]}</span>
                <button className="danger" disabled={busy} onClick={() => cancel(r.id)}>
                  {r.status === "recording" ? "録画を停止" : "予約を取り消す"}
                </button>
              </>
            ) : ended ? (
              <span className="muted">放送終了</span>
            ) : (
              <button className="primary" disabled={busy} onClick={reserve}>
                録画予約
              </button>
            )}
            <button onClick={() => ref.current?.close()}>閉じる</button>
          </div>
        </div>
      )}
    </dialog>
  );
}
