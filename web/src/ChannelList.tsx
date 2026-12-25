import { useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import type { Channel } from "./api";

// これだけ動いたらドラッグとみなす（クリックと区別する）
const DRAG_THRESHOLD = 4;
// 画面の上下端からこの距離に入ったら自動でスクロールする
const SCROLL_EDGE = 48;

type Drag = {
  id: number;
  pointerId: number;
  startY: number;
  active: boolean; // DRAG_THRESHOLD を超えて動いた
  order: number[]; // ドラッグ中の並び（id）
};

/**
 * One broadcast type's channels. Rows can be reordered by dragging
 * (anywhere on the row with a mouse, by the grip with touch) or with the
 * ↑↓ buttons. `onReorder` receives the new order of ids; it should save it
 * and resolve after the list has been reloaded.
 */
export function ChannelList({
  list,
  onReorder,
  onToggle,
}: {
  list: Channel[];
  onReorder: (ids: number[]) => Promise<void>;
  onToggle: (id: number, enabled: boolean) => void;
}) {
  const [drag, setDrag] = useState<Drag | null>(null);
  // 保存した並び。読み直した一覧が届くまで、これで表示する（元の並びに一瞬戻らないように）
  const [pending, setPending] = useState<number[] | null>(null);
  const rows = useRef(new Map<number, HTMLDivElement>());
  const lastY = useRef(0);

  const byId = new Map(list.map((c) => [c.id, c]));
  const baseOrder = pending ?? list.map((c) => c.id);
  const order = drag?.active ? drag.order : baseOrder;
  const shown = order.map((id) => byId.get(id)).filter((c): c is Channel => c !== undefined);

  const save = async (ids: number[]) => {
    if (ids.every((id, i) => id === baseOrder[i])) return;
    setPending(ids);
    try {
      await onReorder(ids);
    } catch {
      // 失敗は onReorder が知らせる
    } finally {
      setPending(null); // onReorder は読み直しまで済ませてから返る
    }
  };

  const move = (id: number, dir: -1 | 1) => {
    const ids = [...baseOrder];
    const i = ids.indexOf(id);
    const j = i + dir;
    if (i < 0 || j < 0 || j >= ids.length) return;
    [ids[i], ids[j]] = [ids[j], ids[i]];
    save(ids);
  };

  // ポインターの位置に合わせて、ドラッグ中の行の入る位置を決める
  const reorderAt = (d: Drag, y: number): Drag => {
    const others = d.order.filter((id) => id !== d.id);
    let index = 0;
    for (const id of others) {
      const el = rows.current.get(id);
      if (!el) continue;
      const r = el.getBoundingClientRect();
      if (y > r.top + r.height / 2) index++;
    }
    const next = [...others.slice(0, index), d.id, ...others.slice(index)];
    return next.every((id, i) => id === d.order[i]) ? d : { ...d, order: next };
  };

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>, id: number) => {
    if (e.button !== 0 || drag) return;
    const target = e.target as HTMLElement;
    if (target.closest("input, button")) return;
    // タッチではつまみからだけ（行のほかの場所はページのスクロールに使う）
    if (e.pointerType !== "mouse" && !target.closest(".grip")) return;
    lastY.current = e.clientY;
    setDrag({ id, pointerId: e.pointerId, startY: e.clientY, active: false, order: baseOrder });
  };

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!drag || e.pointerId !== drag.pointerId) return;
    lastY.current = e.clientY;
    if (!drag.active && Math.abs(e.clientY - drag.startY) < DRAG_THRESHOLD) return;
    // 動き出してからつかむ。押しただけで捕まえると、クリックが行に向いてラベルに届かない
    if (!drag.active) e.currentTarget.setPointerCapture(e.pointerId);
    setDrag((d) => (d ? reorderAt({ ...d, active: true }, e.clientY) : d));
  };

  const finish = (e: ReactPointerEvent<HTMLDivElement>, commit: boolean) => {
    if (!drag || e.pointerId !== drag.pointerId) return;
    const d = drag;
    setDrag(null);
    if (!d.active) return;
    // ドラッグを終えたときのクリックで、ラベル（チェックボックス）が切り替わらないようにする
    const stop = (ev: MouseEvent) => {
      ev.stopPropagation();
      ev.preventDefault();
    };
    window.addEventListener("click", stop, { capture: true, once: true });
    setTimeout(() => window.removeEventListener("click", stop, { capture: true }), 0);
    if (commit) save(d.order);
  };

  // Esc で取りやめ、画面の端では自動スクロール
  const active = drag?.active ?? false;
  useEffect(() => {
    if (!active) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrag(null);
    };
    let raf = 0;
    const tick = () => {
      const y = lastY.current;
      const dy = y < SCROLL_EDGE ? -(SCROLL_EDGE - y) / 4 : y > innerHeight - SCROLL_EDGE ? (y - innerHeight + SCROLL_EDGE) / 4 : 0;
      if (dy) {
        scrollBy(0, dy);
        setDrag((d) => (d?.active ? reorderAt(d, y) : d));
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    addEventListener("keydown", onKey);
    return () => {
      cancelAnimationFrame(raf);
      removeEventListener("keydown", onKey);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active]);

  return (
    <div className={`channel-list${active ? " dragging" : ""}`}>
      {shown.map((c, i) => (
        <div
          key={c.id}
          ref={(el) => {
            if (el) rows.current.set(c.id, el);
            else rows.current.delete(c.id);
          }}
          className={`ch${active && drag?.id === c.id ? " drag" : ""}`}
          onPointerDown={(e) => onPointerDown(e, c.id)}
          onPointerMove={onPointerMove}
          onPointerUp={(e) => finish(e, true)}
          onPointerCancel={(e) => finish(e, false)}
        >
          <span className="grip" title="ドラッグして並べ替え" aria-hidden>
            ⠿
          </span>
          <span className="order">
            <button className="tiny" disabled={i === 0} onClick={() => move(c.id, -1)} aria-label="上へ">
              ↑
            </button>
            <button className="tiny" disabled={i === shown.length - 1} onClick={() => move(c.id, 1)} aria-label="下へ">
              ↓
            </button>
          </span>
          <label>
            <input type="checkbox" checked={c.enabled} onChange={(ev) => onToggle(c.id, ev.target.checked)} />
            {c.name} <span className="muted small">{c.channel}・{c.service_id}</span>
          </label>
        </div>
      ))}
    </div>
  );
}
