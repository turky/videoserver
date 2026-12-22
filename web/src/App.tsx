import { useEffect, useState } from "react";
import { api, type MenuLink } from "./api";
import { ErrorBoundary } from "./ErrorBoundary";
import { Guide } from "./Guide";
import { Recordings } from "./Recordings";
import { Reservations } from "./Reservations";
import { Rules } from "./Rules";
import { Search } from "./Search";
import { Status } from "./Status";
import { fmtSize, usePolling } from "./util";

const PAGES = [
  { id: "guide", label: "番組表", el: <Guide /> },
  { id: "search", label: "検索", el: <Search /> },
  { id: "reservations", label: "予約", el: <Reservations /> },
  { id: "rules", label: "キーワード録画", el: <Rules /> },
  { id: "recordings", label: "録画", el: <Recordings /> },
  { id: "status", label: "設定・状態", el: <Status /> },
];

// "#/search?q=..." のように、ページ名のあとに条件を付けられる
const current = () => location.hash.replace(/^#\/?/, "").split("?")[0] || "guide";

export function App() {
  const [page, setPage] = useState(current);
  useEffect(() => {
    const f = () => setPage(current());
    addEventListener("hashchange", f);
    return () => removeEventListener("hashchange", f);
  }, []);
  const p = PAGES.find((x) => x.id === page) ?? PAGES[0];
  const sys = usePolling(() => api.system(), [], 60_000).data;
  const [links, setLinks] = useState<MenuLink[]>([]);
  useEffect(() => {
    api.ui().then((u) => setLinks(u.links), () => {});
  }, []);
  const diskLow = sys && sys.min_free > 0 && sys.disk.free < sys.min_free;
  return (
    <div className="app">
      <header>
        <span className="brand">videoserver</span>
        <nav>
          {PAGES.map((x) => (
            <a key={x.id} href={`#/${x.id}`} className={x === p ? "on" : ""}>
              {x.label}
            </a>
          ))}
        </nav>
        <div className="header-right">
          {diskLow && (
            <a className="disk-alert" href="#/status">
              ⚠ 録画先の空きが {fmtSize(sys.disk.free)} しかありません
            </a>
          )}
          {links.length > 0 && (
            <nav className="links">
              {links.map((l, i) => (
                <a key={i} href={l.url} {...(l.new_tab ? { target: "_blank", rel: "noreferrer" } : {})}>
                  {l.label}
                </a>
              ))}
            </nav>
          )}
        </div>
      </header>
      <main>
        <ErrorBoundary key={p.id}>{p.el}</ErrorBoundary>
      </main>
    </div>
  );
}
