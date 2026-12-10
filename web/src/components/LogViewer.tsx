import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { logsURL } from "../lib/api";
import { escapeRegExp, logTone, pushLines } from "../lib/explore";
import type { DescribeContainer } from "../lib/types";

const MAX_LINES = 20_000; // kept in the browser
const MAX_SHOWN = 4_000; // drawn at once

type StreamState = "connecting" | "streaming" | "ended" | "error";

/**
 * Live container logs: follow, previous container, timestamps, tail size,
 * search or filter, download. Read-only; the stream is a GET.
 */
export function LogViewer({
  namespace,
  pod,
  containers,
  initialContainer,
}: {
  namespace: string;
  pod: string;
  containers: DescribeContainer[];
  initialContainer?: string;
}) {
  const names = containers.map((c) => c.name);
  const firstApp = containers.find((c) => !c.init)?.name ?? names[0] ?? "";
  const [container, setContainer] = useState(
    initialContainer && names.includes(initialContainer)
      ? initialContainer
      : firstApp,
  );
  const [follow, setFollow] = useState(true);
  const [previous, setPrevious] = useState(false);
  const [timestamps, setTimestamps] = useState(false);
  const [tail, setTail] = useState(500);
  const [query, setQuery] = useState("");
  const [onlyMatches, setOnlyMatches] = useState(false);
  const [wrap, setWrap] = useState(true);
  const [paused, setPaused] = useState(false);
  const [state, setState] = useState<StreamState>("connecting");
  const [message, setMessage] = useState<string>();
  const [run, setRun] = useState(0); // bump to reconnect

  const linesRef = useRef<string[]>([]);
  const [, setVersion] = useState(0);
  const raf = useRef(0);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const frozen = useRef<string[]>([]);

  const flush = useCallback(() => {
    if (raf.current) return;
    raf.current = requestAnimationFrame(() => {
      raf.current = 0;
      setVersion((v) => v + 1);
    });
  }, []);

  useEffect(() => {
    linesRef.current = [];
    setState("connecting");
    setMessage(undefined);
    flush();
    const es = new EventSource(
      logsURL({
        namespace,
        pod,
        container,
        follow: follow && !previous,
        previous,
        timestamps,
        tail,
      }),
    );
    es.addEventListener("lines", (e) => {
      const { lines } = JSON.parse((e as MessageEvent).data) as {
        lines: string[];
      };
      linesRef.current = pushLines(linesRef.current, lines, MAX_LINES);
      setState("streaming");
      flush();
    });
    es.addEventListener("end", () => {
      setState("ended");
      es.close(); // otherwise the browser would reconnect and repeat the log
    });
    es.addEventListener("error", (e) => {
      const data = (e as MessageEvent).data;
      if (typeof data === "string") {
        setMessage((JSON.parse(data) as { error: string }).error);
        setState("error");
        es.close();
      }
    });
    es.onerror = () => {
      // A dropped connection (not a server "error" event): stop here instead
      // of letting EventSource replay the log; "Reconnect" starts again.
      setState((s) => (s === "ended" || s === "error" ? s : "error"));
      setMessage((m) => m ?? "The connection to the log stream was lost.");
      es.close();
    };
    return () => {
      es.close();
      if (raf.current) cancelAnimationFrame(raf.current);
      raf.current = 0;
    };
  }, [namespace, pod, container, follow, previous, timestamps, tail, run, flush]);

  // Pausing freezes what is on screen while lines keep arriving behind it.
  if (!paused) frozen.current = linesRef.current;
  const all = paused ? frozen.current : linesRef.current;

  const q = query.trim();
  const re = useMemo(
    () => (q ? new RegExp(escapeRegExp(q), "gi") : undefined),
    [q],
  );
  const matching = useMemo(
    () => (onlyMatches && q ? all.filter((l) => l.toLowerCase().includes(q.toLowerCase())) : all),
    [all, onlyMatches, q],
  );
  const shown = matching.length > MAX_SHOWN ? matching.slice(-MAX_SHOWN) : matching;
  const hits = q ? all.reduce((n, l) => n + (l.toLowerCase().includes(q.toLowerCase()) ? 1 : 0), 0) : 0;

  // Stay at the bottom while following, unless the person scrolled up.
  const box = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const onScroll = () => {
    const el = box.current;
    if (el) stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
  };
  useLayoutEffect(() => {
    const el = box.current;
    if (el && stick.current && !paused) el.scrollTop = el.scrollHeight;
  });

  const download = () => {
    const blob = new Blob([all.join("\n") + "\n"], { type: "text/plain" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = `${pod}-${container}${previous ? "-previous" : ""}.log`;
    a.click();
    URL.revokeObjectURL(a.href);
  };

  const current = containers.find((c) => c.name === container);
  const label: Record<StreamState, string> = {
    connecting: "Connecting…",
    streaming: follow && !previous ? "Streaming live" : "Loaded",
    ended: "End of log",
    error: "Stopped",
  };

  return (
    <div className="logs">
      <div className="log-controls">
        <label className="field">
          <span>Container</span>
          <select value={container} onChange={(e) => setContainer(e.target.value)}>
            {containers.map((c) => (
              <option key={c.name} value={c.name}>
                {c.name}
                {c.init ? " (init)" : ""}
              </option>
            ))}
          </select>
        </label>
        <label className="field">
          <span>Lines</span>
          <select value={tail} onChange={(e) => setTail(Number(e.target.value))}>
            {[100, 500, 2000, 10000, 20000].map((n) => (
              <option key={n} value={n}>
                last {n.toLocaleString()}
              </option>
            ))}
          </select>
        </label>
        <label className="field grow">
          <span>Search {q && `(${hits} line${hits === 1 ? "" : "s"})`}</span>
          <input
            type="search"
            value={query}
            placeholder="Highlight text…"
            onChange={(e) => setQuery(e.target.value)}
          />
        </label>
        <label className="check">
          <input type="checkbox" checked={onlyMatches} onChange={(e) => setOnlyMatches(e.target.checked)} /> Only matching
        </label>
      </div>
      <div className="log-controls">
        <label className="check" title="Keep the stream open and show new lines as they are written">
          <input type="checkbox" checked={follow && !previous} disabled={previous} onChange={(e) => setFollow(e.target.checked)} /> Follow
        </label>
        <label
          className="check"
          title={
            current?.lastTermination
              ? `Last run ended: ${current.lastTermination}`
              : "The log of the container's previous run (after a restart)"
          }
        >
          <input type="checkbox" checked={previous} onChange={(e) => setPrevious(e.target.checked)} /> Previous container
        </label>
        <label className="check">
          <input type="checkbox" checked={timestamps} onChange={(e) => setTimestamps(e.target.checked)} /> Timestamps
        </label>
        <label className="check">
          <input type="checkbox" checked={wrap} onChange={(e) => setWrap(e.target.checked)} /> Wrap lines
        </label>
        <button type="button" className="btn btn-small" onClick={() => setPaused((p) => !p)}>
          {paused ? "Resume" : "Pause"}
        </button>
        <button type="button" className="btn btn-small" onClick={() => { linesRef.current = []; frozen.current = []; flush(); }}>
          Clear
        </button>
        <button type="button" className="btn btn-small" onClick={download} disabled={!all.length}>
          Download
        </button>
        <button type="button" className="btn btn-small" onClick={() => setRun((r) => r + 1)}>
          Reconnect
        </button>
        <span className={`log-state log-state-${state}`} role="status">
          <span className="live-dot" /> {label[state]}
          {paused && " · paused"} · {all.length.toLocaleString()} lines
        </span>
      </div>
      {message && (
        <div className="alert" role="alert">
          {message}
        </div>
      )}
      <div className={`log-box${wrap ? " wrap" : ""}`} ref={box} onScroll={onScroll}>
        {matching.length > shown.length && (
          <div className="log-note">
            Showing the last {shown.length.toLocaleString()} of {matching.length.toLocaleString()} lines. Download for the rest.
          </div>
        )}
        {shown.length === 0 && state !== "connecting" && !message && (
          <div className="log-note">
            {q && onlyMatches ? "No lines match." : previous ? "This container has no previous run to show." : "No log output."}
          </div>
        )}
        {shown.map((l, i) => (
          <div key={i} className={`log-line ${logTone(l)}`}>
            {re ? <Highlight text={l} re={re} /> : l}
          </div>
        ))}
      </div>
    </div>
  );
}

function Highlight({ text, re }: { text: string; re: RegExp }) {
  const parts: React.ReactNode[] = [];
  let last = 0;
  re.lastIndex = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    if (m[0] === "") {
      re.lastIndex++;
      continue;
    }
    parts.push(text.slice(last, m.index), <mark key={m.index}>{m[0]}</mark>);
    last = m.index + m[0].length;
  }
  parts.push(text.slice(last));
  return (
    <>
      {parts.map((p, i) => (
        <Fragment key={i}>{p}</Fragment>
      ))}
    </>
  );
}
