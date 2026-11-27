import { useRef, useState } from "react";
import { api, type Recording } from "./api";
import { fmtDateTime, fmtRange, fmtSize, STATUS_LABEL, usePolling } from "./util";

export function Recordings() {
  const [fast, setFast] = useState(false);
  const { data, error, reload } = usePolling(
    async () => {
      const recs = await api.recordings();
      // 録画中・エンコード中は進み具合を見せるため短い間隔で更新する
      setFast(recs.some((r) => r.status === "recording" || r.encode.status === "queued" || r.encode.status === "running"));
      return recs;
    },
    [],
    fast ? 2_000 : 10_000,
  );
  const [actionError, setActionError] = useState<string>();
  const [deleting, setDeleting] = useState<Recording | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [bulkDeleting, setBulkDeleting] = useState(false);

  // 一覧から消えたもの・削除できなくなったもの（録画中・エンコード中）は選択から外す
  const deletable = (data ?? []).filter(canDelete);
  const chosen = deletable.filter((r) => selected.has(r.id));
  const toggle = (id: number, on: boolean) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  const selectAll = () => setSelected(new Set(deletable.map((r) => r.id)));
  const selectNone = () => setSelected(new Set());

  const bulkDelete = async (target: "ts" | "all") => {
    setActionError(undefined);
    const failed: string[] = [];
    for (const r of chosen) {
      try {
        await api.deleteRecording(r.id, target);
      } catch (e) {
        failed.push(`${r.title || r.path}: ${e instanceof Error ? e.message : String(e)}`);
      }
    }
    if (failed.length > 0) setActionError(`${failed.length} 件を削除できませんでした。${failed.join(" / ")}`);
    setSelected(new Set());
    setBulkDeleting(false);
    reload();
  };

  const act = async (fn: () => Promise<unknown>) => {
    setActionError(undefined);
    try {
      await fn();
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    }
    reload();
  };

  return (
    <div className="page wide">
      <div className="toolbar">
        <h2>録画</h2>
        {deletable.length > 0 && (
          <span className="select-links">
            <a href="#" onClick={(e) => { e.preventDefault(); selectAll(); }}>
              すべて選択
            </a>
            <a href="#" onClick={(e) => { e.preventDefault(); selectNone(); }}>
              選択解除
            </a>
          </span>
        )}
        <button className="danger" disabled={chosen.length === 0} onClick={() => setBulkDeleting(true)}>
          選択した{chosen.length > 0 ? ` ${chosen.length} 件を` : "ものを"}削除
        </button>
      </div>
      {error && <p className="error">{error}</p>}
      {actionError && <p className="error">{actionError}</p>}
      {data && data.length === 0 && <p className="muted">録画はまだありません。</p>}
      {data && data.length > 0 && (
        <table className="list">
          <thead>
            <tr>
              <th className="check"></th>
              <th>状態</th>
              <th>放送</th>
              <th>局</th>
              <th>番組</th>
              <th>ファイル</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {data.map((r) => (
              <tr key={r.id} className={selected.has(r.id) && canDelete(r) ? "selected" : undefined}>
                <td className="check">
                  <input
                    type="checkbox"
                    aria-label="選択"
                    disabled={!canDelete(r)}
                    title={canDelete(r) ? undefined : "録画中・エンコード中は削除できません"}
                    checked={selected.has(r.id) && canDelete(r)}
                    onChange={(e) => toggle(r.id, e.target.checked)}
                  />
                </td>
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
                <td className="files">
                  <Files r={r} />
                </td>
                <td className="nowrap actions-cell">
                  <EncodeButton r={r} act={act} />
                  <button
                    className="danger small"
                    disabled={!canDelete(r)}
                    title={r.status === "recording" ? "録画中は削除できません" : undefined}
                    onClick={() => setDeleting(r)}
                  >
                    削除
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {deleting && (
        <DeleteDialog
          r={deleting}
          onClose={() => setDeleting(null)}
          onDelete={(target) => act(() => api.deleteRecording(deleting.id, target)).then(() => setDeleting(null))}
        />
      )}
      {bulkDeleting && chosen.length > 0 && (
        <BulkDeleteDialog recs={chosen} onClose={() => setBulkDeleting(false)} onDelete={bulkDelete} />
      )}
    </div>
  );
}

const canDelete = (r: Recording) =>
  r.status !== "recording" && r.encode.status !== "queued" && r.encode.status !== "running";

const hasMP4 = (r: Recording) => r.encode.status === "done" && r.mp4_exists;

function Files({ r }: { r: Recording }) {
  const enc = r.encode;
  return (
    <>
      <div className="file-line">
        <span className="ftype">TS</span>
        {r.file_exists ? (
          <>
            <span className="num">{fmtSize(r.size)}</span>
            {enc.status === "done" && <span className="badge-done">エンコード済</span>}
            <a href={api.recordingFileURL(r.id)} download>
              ダウンロード
            </a>
          </>
        ) : (
          <span className="muted">{r.mp4_exists ? "削除済み" : "ファイルなし"}</span>
        )}
      </div>
      {enc.status === "done" && (
        <div className="file-line">
          <span className="ftype">MP4</span>
          {r.mp4_exists ? (
            <>
              <span className="num">{fmtSize(enc.size)}</span>
              <a href={api.recordingMP4URL(r.id)} target="_blank" rel="noreferrer">
                再生
              </a>
              <a href={api.recordingMP4URL(r.id, true)} download>
                ダウンロード
              </a>
            </>
          ) : (
            <span className="muted">ファイルなし</span>
          )}
        </div>
      )}
      {enc.status === "running" && (
        <div className="file-line">
          <span className="ftype">MP4</span>
          <span className="progress">
            <span style={{ width: `${Math.round((r.encode_progress ?? 0) * 100)}%` }} />
          </span>
          <span className="muted small">エンコード中 {Math.round((r.encode_progress ?? 0) * 100)}%</span>
        </div>
      )}
      {enc.status === "queued" && <div className="muted small">エンコード待ち</div>}
      {enc.status === "failed" && <div className="error small">エンコード失敗: {enc.error}</div>}
    </>
  );
}

function EncodeButton({ r, act }: { r: Recording; act: (fn: () => Promise<unknown>) => void }) {
  const st = r.encode.status;
  if (st === "queued" || st === "running") {
    return (
      <button className="small" onClick={() => act(() => api.cancelEncode(r.id))}>
        エンコード中止
      </button>
    );
  }
  if (st === "done" && r.mp4_exists) return null;
  const canEncode = r.file_exists && r.status !== "recording";
  return (
    <button
      className="small"
      disabled={!canEncode}
      title={r.status === "recording" ? "録画が終わってからエンコードできます" : !r.file_exists ? "TS ファイルがありません" : "MP4 にエンコード"}
      onClick={() => act(() => api.encode(r.id))}
    >
      {st === "failed" || st === "cancelled" ? "再エンコード" : "エンコード"}
    </button>
  );
}

function DeleteDialog({ r, onClose, onDelete }: { r: Recording; onClose: () => void; onDelete: (target: "ts" | "all") => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  const [busy, setBusy] = useState(false);
  const open = (el: HTMLDialogElement | null) => {
    ref.current = el;
    if (el && !el.open) el.showModal();
  };
  const del = (target: "ts" | "all") => {
    setBusy(true);
    onDelete(target);
  };
  const mp4 = hasMP4(r);
  return (
    <dialog ref={open} className="dialog narrow" onClose={onClose}>
      <div className="dialog-body">
        <h2>録画を削除</h2>
        <p>{r.title || r.path}</p>
        {mp4 ? (
          <p className="muted small">
            MP4 があります。TS だけを消すと、MP4 は残り一覧からも再生・ダウンロードできます。
          </p>
        ) : (
          <p className="muted small">
            {r.file_exists ? `TS ファイル（${fmtSize(r.size)}）を削除し、一覧からも消します。` : "ファイルはもうありません。一覧から消します。"}
            元に戻せません。
          </p>
        )}
        <div className="actions">
          {mp4 ? (
            <>
              {r.file_exists && (
                <button className="danger" disabled={busy} onClick={() => del("ts")}>
                  TS だけ削除
                </button>
              )}
              <button className="danger" disabled={busy} onClick={() => del("all")}>
                {r.file_exists ? "TS と MP4 を削除" : "MP4 を削除"}
              </button>
            </>
          ) : (
            <button className="danger" disabled={busy} onClick={() => del("all")}>
              削除
            </button>
          )}
          <button onClick={() => ref.current?.close()}>キャンセル</button>
        </div>
      </div>
    </dialog>
  );
}

function BulkDeleteDialog({
  recs,
  onClose,
  onDelete,
}: {
  recs: Recording[];
  onClose: () => void;
  onDelete: (target: "ts" | "all") => Promise<void>;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [busy, setBusy] = useState(false);
  const open = (el: HTMLDialogElement | null) => {
    ref.current = el;
    if (el && !el.open) el.showModal();
  };
  const del = (target: "ts" | "all") => {
    setBusy(true);
    onDelete(target);
  };
  const withMP4 = recs.filter(hasMP4).length;
  const tsSize = recs.reduce((n, r) => n + (r.file_exists ? r.size : 0), 0);
  const mp4Size = recs.reduce((n, r) => n + (hasMP4(r) ? r.encode.size : 0), 0);
  return (
    <dialog ref={open} className="dialog narrow" onClose={onClose}>
      <div className="dialog-body">
        <h2>{recs.length} 件の録画を削除</h2>
        <ul className="bulk-list small">
          {recs.map((r) => (
            <li key={r.id}>
              {r.title || r.path}
              {hasMP4(r) && <span className="badge-done">MP4あり</span>}
            </li>
          ))}
        </ul>
        <p className="muted small">
          TS 合計 {fmtSize(tsSize)}
          {withMP4 > 0 && `、MP4 合計 ${fmtSize(mp4Size)}（${withMP4} 件）`}。
          {withMP4 > 0
            ? "「TS だけ削除」では MP4 のある録画は MP4 を残し、MP4 のない録画は一覧からも消します。"
            : "ファイルを削除し、一覧からも消します。"}
          元に戻せません。
        </p>
        <div className="actions">
          {withMP4 > 0 ? (
            <>
              <button className="danger" disabled={busy} onClick={() => del("ts")}>
                TS だけ削除
              </button>
              <button className="danger" disabled={busy} onClick={() => del("all")}>
                TS と MP4 を削除
              </button>
            </>
          ) : (
            <button className="danger" disabled={busy} onClick={() => del("all")}>
              {recs.length} 件を削除
            </button>
          )}
          <button disabled={busy} onClick={() => ref.current?.close()}>
            キャンセル
          </button>
        </div>
      </div>
    </dialog>
  );
}
