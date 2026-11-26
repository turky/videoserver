import { useEffect, useState } from "react";
import { Guide } from "./Guide";
import { Recordings } from "./Recordings";
import { Reservations } from "./Reservations";
import { Status } from "./Status";

const PAGES = [
  { id: "guide", label: "番組表", el: <Guide /> },
  { id: "reservations", label: "予約", el: <Reservations /> },
  { id: "recordings", label: "録画", el: <Recordings /> },
  { id: "status", label: "設定・状態", el: <Status /> },
];

const current = () => location.hash.replace(/^#\/?/, "") || "guide";

export function App() {
  const [page, setPage] = useState(current);
  useEffect(() => {
    const f = () => setPage(current());
    addEventListener("hashchange", f);
    return () => removeEventListener("hashchange", f);
  }, []);
  const p = PAGES.find((x) => x.id === page) ?? PAGES[0];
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
      </header>
      <main>{p.el}</main>
    </div>
  );
}
