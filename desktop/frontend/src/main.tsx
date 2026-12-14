import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Monitor,
  ArrowUpRight,
  ChevronDown,
  Copy,
  Ellipsis,
  Globe2,
  Inbox,
  Link2,
  Plus,
  Search,
  Server,
  Settings,
  SquareTerminal,
  Star,
  Trash2,
  X,
  Zap,
  Activity,
} from "lucide-react";
import {
  controller,
  agent,
  type Share,
  type Library,
  type Preview,
} from "./bridge";
import "./style.css";
import Hosting from "./Hosting";

const phase: Record<string, string> = {
  listening: "Ready",
  connecting: "Connecting",
  connected: "Connected",
  reconnecting: "Reconnecting",
  failed: "Failed",
  disconnected: "Disconnected",
};
type Page = "Remote" | "This Mac" | "Shared with me" | "Favorites" | "Settings";
type Panel = "admin" | "join" | "details" | "remove" | "diagnostics";
function Status({ state }: { state: string }) {
  return (
    <span className="status">
      <i className={state} />
      {phase[state] || "Starting"}
    </span>
  );
}
function timing(s: Share) {
  if (s.Phase === "reconnecting")
    return s.RetryMS > 0
      ? "Retry in " + Math.ceil(s.RetryMS / 1000) + " s"
      : "Retrying";
  if (s.Phase !== "connected" || !s.SetupMS) return "";
  const duration =
    s.SetupMS < 1000 ? s.SetupMS + " ms" : (s.SetupMS / 1000).toFixed(1) + " s";
  return (
    "Connected in " +
    duration +
    (s.Retries
      ? " after " + s.Retries + (s.Retries === 1 ? " retry" : " retries")
      : "")
  );
}
function Badge({ web }: { web: boolean }) {
  return (
    <span className={"badge " + (web ? "web" : "tcp")}>
      {web ? <Globe2 /> : <SquareTerminal />}
    </span>
  );
}
function App() {
  const [lib, setLib] = useState<Library>(),
    [offline, setOffline] = useState("");
  const [managed, setManaged] = useState("");
  const [page, setPage] = useState<Page>("Shared with me"),
    [host, setHost] = useState("");
  const [query, search] = useState(""),
    [type, setType] = useState("All types");
  const [favorites, setFavorites] = useState<string[]>(() =>
    JSON.parse(localStorage.getItem("favorites") || "[]"),
  );
  const [panel, setPanel] = useState<Panel>(),
    [selected, select] = useState("");
  const [uri, setUri] = useState(""),
    [preview, setPreview] = useState<Preview>(),
    [error, setError] = useState("");
  const [busy, setBusy] = useState(false),
    [login, setLogin] = useState(false);
  const [toast, notify] = useState(""),
    [warm, setWarm] = useState(localStorage.getItem("warm") === "true");
  const warmed = useRef(new Set<string>()),
    dialog = useRef<HTMLDialogElement>(null),
    input = useRef<HTMLInputElement>(null);
  const shares = lib?.Shares || [],
    item = shares.find((s) => s.ID === selected);
  const managedHosts = lib?.Hosts || [];
  const remote = managedHosts.find((h) => h.ID === managed);
  const hosts = Array.from(new Set(shares.map((s) => s.Host).filter(Boolean)));
  const online = lib?.Online && !offline;
  const shown = shares.filter(
    (s) =>
      (page !== "Favorites" || favorites.includes(s.ID)) &&
      (!host || host === s.Host) &&
      (type === "All types" || s.HTTP === (type === "HTTP")) &&
      [s.Host, s.Name, s.Endpoint]
        .join(" ")
        .toLowerCase()
        .includes(query.toLowerCase()),
  );
  function navigate(p: Page, h = "") {
    setManaged(p === "Remote" ? h : "");
    setPage(p);
    setHost(p === "Remote" ? "" : h);
    search("");
    setType("All types");
  }
  function show(p?: Panel, id = "", link = "") {
    select(id);
    setError("");
    setUri(link);
    setPreview(undefined);
    setPanel(p);
  }
  function favorite(id: string) {
    const next = favorites.includes(id)
      ? favorites.filter((i) => i !== id)
      : [...favorites, id];
    localStorage.setItem("favorites", JSON.stringify(next));
    setFavorites(next);
  }
  async function refresh() {
    try {
      setLib(await agent().Library());
      setOffline("");
    } catch (e) {
      setOffline(String(e));
    }
  }
  useEffect(() => {
    let stopped = false,
      timer: number;
    async function tick() {
      try {
        if (!document.querySelector("dialog[open]")) {
          const link = await agent().TakeInvitation();
          if (link)
            show(
              link.startsWith("peerway://admin#") ? "admin" : "join",
              "",
              link === "join" ? "" : link,
            );
        }
        await refresh();
      } catch {
        setOffline("Starting Peerway…");
      }
      if (!stopped) timer = window.setTimeout(tick, 1600);
    }
    tick();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, []);
  useEffect(() => {
    if (page === "Settings")
      agent()
        .Login()
        .then(setLogin)
        .catch((e) => notify(String(e)));
  }, [page]);
  useEffect(() => {
    if (host && lib && !hosts.includes(host)) navigate("Shared with me");
    if (warm && online)
      for (const s of shares) {
        if (s.HTTP && s.Phase === "listening" && !warmed.current.has(s.ID)) {
          warmed.current.add(s.ID);
          agent()
            .Connect(s.ID)
            .catch((e) => notify(String(e)));
        }
      }
  }, [lib, warm, online]);
  useEffect(() => {
    if (panel) dialog.current?.showModal();
    else dialog.current?.close();
  }, [panel]);
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (!e.metaKey || panel || document.querySelector("dialog[open]")) return;
      if (e.key === "f") input.current?.focus();
      else if (e.key === "j") show("join");
      else if (e.key === ",") navigate("Settings");
      else return;
      e.preventDefault();
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, [panel]);
  useEffect(() => {
    const t = setTimeout(() => notify(""), 3200);
    return () => clearTimeout(t);
  }, [toast]);
  async function run(fn: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      if (panel) setError(String(e));
      else notify(String(e));
    } finally {
      setBusy(false);
    }
  }
  async function copy(text: string) {
    if (!(await window.runtime.ClipboardSetText(text)))
      throw Error("Could not copy to clipboard.");
    if (panel) show();
    notify("Copied to clipboard");
  }
  async function join() {
    if (!preview) {
      if (panel === "admin") {
        const meta = await controller().Preview(uri);
        setPreview({
          ...meta,
          Service: "Peerway administration",
          Kind: "admin",
        });
      } else setPreview(await agent().Preview(uri));
      return;
    }
    if (panel === "admin") {
      const id = await controller().Pair(uri);
      show();
      await refresh();
      navigate("Remote", id);
      notify("Host paired");
      return;
    }
    await agent().Join(uri);
    show();
    navigate("Shared with me");
    notify("Service added");
    await refresh();
  }
  const diagnostics = [
    "Peerway • macOS",
    "Agent " + (lib?.Version || "unavailable"),
    offline || "Network " + (online ? "online" : "offline"),
    "Discovery " + (lib?.Bootstrapped ? "ready" : "starting"),
    ...shares.map(
      (s, i) =>
        i +
        1 +
        ". " +
        (s.HTTP ? "HTTP" : "TCP") +
        " · " +
        (phase[s.Phase] || "Starting") +
        (s.Path ? " · " + s.Path : "") +
        (timing(s) ? " · " + timing(s) : ""),
    ),
  ].join("\n");
  return (
    <>
      <aside>
        <div className="brand">
          <span>
            <Link2 />
          </span>
          Peerway
        </div>
        <button
          className={page === "Shared with me" && !host ? "active" : ""}
          onClick={() => navigate("Shared with me")}
        >
          <Inbox />
          Shared with me<b>{shares.length}</b>
        </button>
        <button
          className={page === "Favorites" ? "active" : ""}
          onClick={() => navigate("Favorites")}
        >
          <Star />
          Favorites
        </button>
        <div className="sidebar-scroll">
          <h4>My hosts</h4>
          <button
            className={page === "This Mac" ? "active" : ""}
            onClick={() => navigate("This Mac")}
          >
            <Monitor />
            This Mac
          </button>
          {managedHosts.map((h) => (
            <button
              key={h.ID}
              className={managed === h.ID ? "active" : ""}
              title={h.Name + " · " + h.ID}
              onClick={() => navigate("Remote", h.ID)}
            >
              <Server />
              <span className="truncate">{h.Name}</span>
              {h.Phase === "connected" && <i className="connected" />}
            </button>
          ))}
          <button onClick={() => show("admin")}>
            <Plus />
            Add host
          </button>
          {!!hosts.length && <h4>Shared by</h4>}
          <div className="hosts">
            {hosts.map((h) => (
              <button
                className={host === h ? "active" : ""}
                key={h}
                onClick={() => navigate("Shared with me", h)}
              >
                <Server />
                <span className="truncate">{h}</span>
              </button>
            ))}
          </div>
        </div>
        <footer>
          <button
            className={page === "Settings" ? "active" : ""}
            onClick={() => navigate("Settings")}
          >
            <Settings />
            Settings
          </button>
          <button className="network" onClick={() => show("diagnostics")}>
            <i className={online ? "connected" : "failed"} />
            {online
              ? "Agent online"
              : offline
                ? "Agent unavailable"
                : "Connecting…"}
          </button>
        </footer>
      </aside>
      <main>
        {page === "This Mac" || page === "Remote" ? (
          page === "Remote" && !remote ? (
            <p>
              Managed host unavailable. Select another host or check the local
              agent.
            </p>
          ) : (
            <Hosting
              key={managed || "mac"}
              remote={remote}
              notify={notify}
              onForget={() => {
                navigate("This Mac");
                refresh();
              }}
            />
          )
        ) : (
          <>
            <header>
              <h1 className="truncate">{host || page}</h1>
              {page !== "Settings" && (
                <button
                  className="primary"
                  onClick={() => show("join")}
                  title="⌘J"
                >
                  <Plus />
                  Join service
                </button>
              )}
            </header>
            {offline && <p className="error">{offline}</p>}
            {page === "Settings" ? (
              <>
                <h4>General</h4>
                <label className="setting">
                  <div>
                    Launch at login
                    <p>Start Peerway when you sign in to this Mac.</p>
                  </div>
                  <input
                    type="checkbox"
                    checked={login}
                    onChange={() =>
                      run(async () => {
                        await agent().SetLogin(!login);
                        setLogin(!login);
                      })
                    }
                  />
                </label>
                <label className="setting">
                  <div>
                    Preconnect web services
                    <p>
                      Connect once at startup and when you add a web service.
                      Idle sessions still close automatically.
                    </p>
                  </div>
                  <input
                    type="checkbox"
                    checked={warm}
                    onChange={() => {
                      localStorage.setItem("warm", String(!warm));
                      setWarm(!warm);
                      warmed.current.clear();
                    }}
                  />
                </label>
                <h4>Connection</h4>
                <div className="setting">
                  <div>
                    Local agent
                    <p>Closing the window keeps Peerway in the menu bar.</p>
                  </div>
                  <button
                    className="outline"
                    onClick={() => show("diagnostics")}
                  >
                    <Activity />
                    Diagnostics
                  </button>
                </div>
              </>
            ) : (
              <>
                <div className="tools">
                  <label className="search">
                    <Search />
                    <input
                      type="search"
                      ref={input}
                      placeholder="Search services"
                      aria-label="Search services"
                      value={query}
                      onChange={(e) => search(e.target.value)}
                    />
                    {!query && <kbd>⌘ F</kbd>}
                  </label>
                  <label className="filter">
                    <select
                      aria-label="Service type"
                      value={type}
                      onChange={(e) => setType(e.target.value)}
                    >
                      <option>All types</option>
                      <option>HTTP</option>
                      <option>TCP</option>
                    </select>
                    <ChevronDown />
                  </label>
                </div>
                {!!shown.length && (
                  <div className="grid columns">
                    <span>Service</span>
                    <span>Status</span>
                  </div>
                )}
                {shown.map((s) => (
                  <div className="grid row" key={s.ID}>
                    <button
                      className="summary"
                      onClick={() => show("details", s.ID)}
                    >
                      <Badge web={s.HTTP} />
                      <span className="truncate">
                        <strong>
                          {s.Name}
                          {favorites.includes(s.ID) && (
                            <Star className="gold" />
                          )}
                        </strong>
                        <small>
                          {s.Host && s.Host + " · "}
                          {s.HTTP ? "HTTP" : "TCP · " + s.Endpoint}
                        </small>
                      </span>
                    </button>
                    <Status state={offline ? "disconnected" : s.Phase} />
                    <button
                      className="outline action"
                      disabled={
                        !!offline || busy || !s.Phase || s.Phase === "failed"
                      }
                      onClick={() =>
                        run(() =>
                          s.HTTP ? agent().Open(s.ID) : copy(s.Endpoint),
                        )
                      }
                    >
                      {s.HTTP ? (
                        <>
                          Open
                          <ArrowUpRight />
                        </>
                      ) : (
                        <>
                          Copy
                          <Copy />
                        </>
                      )}
                    </button>
                    <button
                      className="icon"
                      aria-label={"Details for " + s.Name}
                      onClick={() => show("details", s.ID)}
                    >
                      <Ellipsis />
                    </button>
                  </div>
                ))}
                {!shown.length && !offline && (
                  <section className="empty">
                    <Inbox />
                    <h2>
                      {!lib
                        ? "Loading services…"
                        : query || type !== "All types"
                          ? "No matching services"
                          : page === "Favorites"
                            ? "No favorites yet"
                            : "No shared services yet"}
                    </h2>
                    <p>
                      {query || type !== "All types"
                        ? "Try a different name or service type."
                        : page === "Favorites"
                          ? "Select a service and click the star to save it here."
                          : "Join a service with an invitation from its host."}
                    </p>
                  </section>
                )}
              </>
            )}
          </>
        )}
      </main>
      <dialog
        ref={dialog}
        onCancel={(e) => {
          e.preventDefault();
          if (!busy) show();
        }}
      >
        <button
          className="icon close"
          aria-label="Close"
          disabled={busy}
          onClick={() => show()}
        >
          <X />
        </button>
        {(panel === "admin" || panel === "join") && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              run(join);
            }}
          >
            <h2>
              {panel === "admin"
                ? preview
                  ? "Pair administrator?"
                  : "Add host"
                : preview
                  ? "Review invitation"
                  : "Join service"}
            </h2>
            {preview ? (
              <>
                <h3>{preview.Service}</h3>
                <p>
                  {preview.Host} · {preview.Kind.toUpperCase()} · Expires{" "}
                  {new Date(preview.Expires).toLocaleString()}
                </p>
                <p>
                  {panel === "admin"
                    ? "This Mac will be able to add and remove services, invite recipients and revoke access on this host. Verify the sender and host name before pairing. Direct peers can see each other’s IP addresses."
                    : "These names come from the invitation. Only join if you trust the sender. A direct connection can reveal your IP addresses to the host."}
                </p>
              </>
            ) : (
              <>
                {panel === "admin" ? (
                  <>
                    <p>
                      Paste a one-use administrator link from the host. On
                      Unraid, run this in the server terminal.
                    </p>
                    <pre>
                      docker exec peerway peerway admin invite --host HomeServer
                    </pre>
                  </>
                ) : (
                  <p>Paste the invitation link you received from the host.</p>
                )}
                <textarea
                  autoFocus
                  disabled={busy}
                  maxLength={4096}
                  placeholder={
                    panel === "admin" ? "peerway://admin#…" : "peerway://join#…"
                  }
                  value={uri}
                  spellCheck={false}
                  onChange={(e) => {
                    setUri(e.target.value);
                    setError("");
                  }}
                />
              </>
            )}
            <div className="buttons">
              <button
                type="button"
                disabled={busy}
                onClick={() => (preview ? show(panel, "", uri) : show())}
              >
                {preview ? "Back" : "Cancel"}
              </button>
              <button className="primary" disabled={!uri.trim() || busy}>
                {busy
                  ? "Working…"
                  : preview
                    ? panel === "admin"
                      ? "Pair host"
                      : "Accept invitation"
                    : "Review invitation"}
              </button>
            </div>
          </form>
        )}
        {panel === "diagnostics" && (
          <>
            <h2>Diagnostics</h2>
            <pre>{diagnostics}</pre>
            <p>
              Includes connection states and agent version. Service names, links
              and keys are excluded.
            </p>
            <button
              className="outline"
              onClick={() => run(() => copy(diagnostics))}
            >
              <Copy />
              Copy diagnostics
            </button>
          </>
        )}
        {panel === "details" && item && (
          <>
            <div className="heading">
              <Badge web={item.HTTP} />
              <h2>{item.Name}</h2>
              <button
                className="icon"
                aria-label="Favorite"
                onClick={() => favorite(item.ID)}
              >
                <Star className={favorites.includes(item.ID) ? "gold" : ""} />
              </button>
            </div>
            <p>
              {item.Host && item.Host + " · "}
              {item.HTTP ? "HTTP" : "TCP"}
            </p>
            <Status state={item.Phase} />
            <p>
              {item.Phase === "connected"
                ? (item.Path ? item.Path + " · " : "") +
                  "Direct, encrypted session. " +
                  timing(item)
                : item.Phase === "listening"
                  ? "The local listener is ready. Peerway connects on first use."
                  : item.Phase === "reconnecting"
                    ? timing(item) +
                      ". Reopen any interrupted streams once connected."
                    : item.Phase === "failed"
                      ? "Check whether another app is using the local port."
                      : "A direct session has not been established."}
            </p>
            <button
              className="endpoint"
              onClick={() => run(() => copy(item.Endpoint))}
            >
              <code>{item.Endpoint}</code>
              <Copy />
            </button>
            <div className="buttons">
              <button
                className="danger"
                disabled={busy}
                onClick={() => show("remove", item.ID)}
              >
                <Trash2 />
                Remove…
              </button>
              {["disconnected", "listening"].includes(item.Phase) && (
                <button
                  className="outline"
                  onClick={() =>
                    run(async () => {
                      await agent().Connect(item.ID);
                      await refresh();
                    })
                  }
                >
                  <Zap />
                  Connect now
                </button>
              )}
            </div>
          </>
        )}
        {panel === "remove" && item && (
          <>
            <h2>Remove {item.Name}?</h2>
            <p>
              This closes active connections and removes this pairing from this
              Mac. You’ll need a new invitation to reconnect. The host and other
              recipients keep their access.
            </p>
            <div className="buttons">
              <button disabled={busy} onClick={() => show()}>
                Cancel
              </button>
              <button
                disabled={busy}
                className="red"
                onClick={() =>
                  run(async () => {
                    await agent().Remove(item.ID);
                    if (favorites.includes(item.ID)) favorite(item.ID);
                    show();
                    await refresh();
                    notify("Service removed");
                  })
                }
              >
                Remove service
              </button>
            </div>
          </>
        )}
        {(panel === "remove" || panel === "details") && !item && (
          <p>Service no longer available.</p>
        )}
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
      </dialog>
      {toast && (
        <div className="toast" role="status">
          {toast}
        </div>
      )}
    </>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
