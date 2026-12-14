import { useEffect, useRef, useState } from "react";
import {
  Check,
  Copy,
  Globe2,
  Link2,
  Monitor,
  Plus,
  Send,
  SlidersHorizontal,
  SquareTerminal,
  Trash2,
  Users,
  X,
} from "lucide-react";
import {
  hostAPI,
  controller,
  type ManagedHost,
  type Dashboard,
  type Grant,
  type Invitation,
  type Service,
} from "./bridge";
import "./hosting.css";

type Tab = "Services" | "Shares" | "Invitations";
type Action =
  | "add"
  | "edit"
  | "info"
  | "forget"
  | "details"
  | "delete"
  | "share"
  | "link"
  | "cancel"
  | "revoke";
const empty: Service = { Name: "", Kind: "http", Target: "" };
const titles = {
  add: "Add service",
  details: "Service details",
  edit: "Edit service",
  info: "Host details",
  forget: "Forget this host?",
  delete: "Remove service?",
  share: "Share service",
  link: "Invitation created",
  cancel: "Cancel invitation?",
  revoke: "Revoke access?",
};
const hints = {
  Services: "Add a web app or TCP service running on this Mac to share it.",
  Shares: "Recipients appear here after they accept an invitation.",
  Invitations: "Create a one-use invitation from the Services tab.",
};
const names = {
  Services: "Services",
  Shares: "Active shares",
  Invitations: "Pending invitations",
};
function badge(s: Service) {
  return (
    <span className={"badge " + (s.Kind === "http" ? "web" : "tcp")}>
      {s.Kind === "http" ? <Globe2 /> : <SquareTerminal />}
    </span>
  );
}
function message(e: unknown) {
  const text = String(e).replace(/^Error: /, "");
  return text === "unknown operation"
    ? "Update the running peerwayd to manage This Mac."
    : text;
}
export default function Hosting({
  notify,
  remote,
  onForget,
}: {
  notify: (s: string) => void;
  remote?: ManagedHost;
  onForget: () => void;
}) {
  const api = hostAPI(remote);
  const [limit, setLimit] = useState<number>();
  const [original, setOriginal] = useState("");
  const prefKey = remote ? "hostName-" + remote.ID : "hostName";

  const [data, setData] = useState<Dashboard>(),
    [tab, setTab] = useState<Tab>("Services");
  const [action, setAction] = useState<Action>(),
    [service, setService] = useState(empty),
    [grant, setGrant] = useState<Grant>();
  const [host, setHost] = useState(
      localStorage.getItem(prefKey) || remote?.Name || "My Mac",
    ),
    [label, setLabel] = useState(""),
    [expiry, setExpiry] = useState("24h");
  const [link, setLink] = useState<Invitation>(),
    [copied, setCopied] = useState(false);
  const [issue, setIssue] = useState(""),
    [offline, setOffline] = useState(""),
    [busy, setBusy] = useState(false),
    [result, setResult] = useState("");
  const modal = useRef<HTMLDialogElement>(null),
    round = useRef(0);
  const { Name, Target, Kind } = service,
    web = Kind === "http";
  const pending = data?.Invitations.find((g) => g.ID === link?.ID);
  const redeemed = data?.Shares.some((g) => g.ID === link?.ID);
  const ready = pending?.Phase === "enrolling" && !offline;
  async function refresh() {
    const id = ++round.current;
    try {
      const next = await api.Snapshot();
      if (id === round.current) {
        setData(next);
        setOffline("");
      }
    } catch (e) {
      if (id === round.current) setOffline(message(e));
      return false;
    }
    return true;
  }
  useEffect(() => {
    let stopped = false,
      timer: number;
    async function tick() {
      const success = await refresh();
      if (!stopped)
        timer = window.setTimeout(
          tick,
          remote ? (success ? 3000 : 2000) : 1600,
        );
    }
    tick();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, []);
  useEffect(() => {
    if (action) {
      modal.current?.showModal();
      modal.current
        ?.querySelector<HTMLInputElement>("input[placeholder]")
        ?.focus();
    } else modal.current?.close();
  }, [action]);
  function open(a?: Action, s = empty, g?: Grant) {
    setLimit(undefined);
    setOriginal(s.Target);
    setService(s);
    setGrant(g);
    setAction(a);
    setIssue("");
    setResult("");
    setLink(undefined);
    setCopied(false);
    setLabel("");
    setExpiry("24h");
  }
  function update(changes: Partial<Service>) {
    setService({ ...service, ...changes });
    setIssue("");
    setResult("");
  }
  async function run(fn: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setResult("");
    setIssue("");
    try {
      await fn();
    } catch (e) {
      setIssue(message(e));
    } finally {
      setBusy(false);
    }
  }
  async function submit() {
    if (action === "share") {
      const created = await api.Invite(
        Name,
        Target,
        host.trim(),
        label.trim(),
        expiry,
      );
      setLink(created);
      setAction("link");
      setTab("Invitations");
      await refresh();
      localStorage.setItem(prefKey, host.trim());
      return;
    }
    if (action === "forget" && remote) {
      await controller().Forget(remote.ID);
      open();
      onForget();
      notify("Host forgotten");
      return;
    }
    if (action === "edit") {
      await api.Update(Name, original, Kind, Target.trim());
      notify("Service updated");
    }
    if (action === "add") {
      await api.Add(Name.trim(), Kind, Target.trim());
      setTab("Services");
      notify("Service added");
    }
    if (action === "delete") {
      await api.Delete(Name, Target);
      notify("Service removed");
    }
    if (action === "cancel" && grant) {
      await api.Cancel(grant.ID);
      notify("Invitation canceled");
    }
    if (action === "revoke" && grant) {
      await api.Revoke(grant.ID);
      notify("Access revoked");
    }
    open();
    await refresh();
  }
  function test() {
    run(async () =>
      setResult(
        remote
          ? await api.Test(Kind, Target.trim(), Name)
          : await api.Test(Kind, Target.trim()),
      ),
    );
  }
  const group = data?.[tab];
  const selected = grant?.Label || grant?.ID;
  const destructive =
    action === "forget" ||
    action === "delete" ||
    action === "cancel" ||
    action === "revoke";
  return (
    <>
      <header>
        <h1 className="truncate">{remote?.Name || "This Mac"}</h1>
        <button
          className="outline host-info"
          onClick={() => open("info")}
          title="Host details and advanced settings"
        >
          {remote && (
            <i
              className={offline ? "failed" : data ? "connected" : "connecting"}
            />
          )}
          {remote
            ? offline ? "Offline" : data ? "Connected" : "Connecting…"
            : "Host details"}
          <SlidersHorizontal />
        </button>
        <button
          className="primary"
          disabled={!data || !!offline}
          onClick={() => open("add")}
        >
          <Plus />
          Add service
        </button>
      </header>
      <nav className="host-tabs">
        {(["Services", "Shares", "Invitations"] as Tab[]).map((t) => (
          <button key={t} aria-pressed={tab === t} onClick={() => setTab(t)}>
            {names[t]} <span>{data?.[t].length ?? "–"}</span>
          </button>
        ))}
      </nav>
      {offline && <p className="error">{offline}</p>}
      {!offline && !data && <p>Loading services…</p>}
      {group?.length === 0 && !offline && (
        <section className="empty">
          {tab === "Services" ? (
            <Monitor />
          ) : tab === "Shares" ? (
            <Users />
          ) : (
            <Link2 />
          )}
          <h2>No {names[tab].toLowerCase()} yet</h2>
          <p>
            {remote && tab === "Services"
              ? "Add a web app or TCP service running on this host."
              : hints[tab]}
          </p>
        </section>
      )}
      {tab === "Services"
        ? data?.Services.map((s) => {
            const count = data.Shares.filter(
              (g) => g.Name === s.Name && g.Target === s.Target,
            ).length;
            return (
              <div className="host-row" key={s.Name}>
                <button className="summary" onClick={() => open("details", s)}>
                  {badge(s)}
                  <span className="truncate">
                    <strong>{s.Name}</strong>
                    <small>
                      {s.Kind.toUpperCase()} · {s.Target}
                    </small>
                  </span>
                </button>
                <span className="status">
                  {count
                    ? count + (count === 1 ? " share" : " shares")
                    : data.Invitations.some(
                          (g) => g.Name === s.Name && g.Target === s.Target,
                        )
                      ? "Invite pending"
                      : "Private"}
                </span>
                <button
                  className="outline"
                  disabled={!!offline}
                  onClick={() => open("share", s)}
                >
                  <Send />
                  Share
                </button>
              </div>
            );
          })
        : data?.[tab].map((g) => {
            const invite = tab === "Invitations";
            const status = invite
              ? g.Phase === "enrolling"
                ? "Ready"
                : g.Phase === "failed"
                  ? "Failed"
                  : "Starting"
              : g.Phase === "connected"
                ? "Connected"
                : g.Phase === "announced"
                  ? "Available"
                  : g.Phase === "failed"
                    ? "Failed"
                    : "Starting";
            return (
              <div className="host-row" key={g.ID}>
                <div className="truncate" title={g.ID}>
                  <strong>
                    {g.Name} · {g.Label || g.ID}
                  </strong>
                  <small>
                    {invite
                      ? "Expires " + new Date(g.Expires).toLocaleString()
                      : g.Target}{" "}
                    · {g.ID.slice(-6)}
                  </small>
                </div>
                <span className="status">
                  <i className={g.Phase} />
                  {status}
                </span>
                <button
                  className="outline"
                  disabled={!!offline}
                  onClick={() => open(invite ? "cancel" : "revoke", empty, g)}
                >
                  {invite ? "Cancel" : "Revoke"}
                </button>
              </div>
            );
          })}
      <dialog
        className="hosting"
        ref={modal}
        onCancel={(e) => {
          e.preventDefault();
          if (!busy) open();
        }}
      >
        <button
          className="icon close"
          aria-label="Close"
          disabled={busy}
          onClick={() => open()}
        >
          <X />
        </button>
        {action && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (
                action === "edit" ||
                action === "add" ||
                action === "share" ||
                destructive
              )
                run(submit);
            }}
          >
            <h2>{titles[action]}</h2>
            {action === "info" && (
              <>
                <h3>{remote?.Name || "This Mac"}</h3>
                {remote && <p>Peerway administrator · Direct Noise connection</p>}
                <pre>
                  {remote && "Pairing " + remote.ID + "\n"}
                  {data && !offline
                    ? "Agent " + data.Version + "\nUptime " + data.Uptime
                    : "Host unavailable"}
                </pre>
                {!!data?.MappingLimit && !offline && (
                  <details className="advanced-host">
                    <summary>Advanced connection settings</summary>
                    <label>
                      NAT traversal
                      <select
                        disabled={busy || data.MappingLocked}
                        value={limit ?? data.MappingLimit}
                        onChange={(e) => {
                          setLimit(Number(e.target.value));
                          setIssue("");
                          setResult("");
                        }}
                      >
                        <option value={256}>Conservative · 256 sockets</option>
                        <option value={384}>Balanced · 384 sockets (default)</option>
                        <option value={512}>Performance · 512 sockets</option>
                      </select>
                    </label>
                    <p>
                      More temporary UDP sockets can shorten long connection
                      attempts on some networks. They use more resources on
                      this host and its router.
                    </p>
                    {data.MappingLocked ? (
                      <p>The host configuration controls this setting.</p>
                    ) : (
                      <button
                        type="button"
                        className="primary"
                        disabled={busy || !limit || limit === data.MappingLimit}
                        onClick={() =>
                          run(async () => {
                            if (!limit) return;
                            await api.SetMappingLimit(limit);
                            setData((old) => old && { ...old, MappingLimit: limit });
                            setLimit(undefined);
                            setResult("Saved for new connections. Active sessions are unchanged.");
                            await refresh();
                          })
                        }
                      >
                        {busy ? "Saving…" : "Save setting"}
                      </button>
                    )}
                  </details>
                )}
                {remote && (
                  <>
                    <p>
                      To revoke access on the host, run{" "}
                      <code>peerway admin revoke {remote.ID}</code> inside the
                      host’s Peerway installation.
                    </p>
                    <button
                      type="button"
                      className="danger"
                      disabled={busy}
                      onClick={() => open("forget")}
                    >
                      Forget host…
                    </button>
                  </>
                )}
              </>
            )}
            {remote && action === "forget" && (
              <>
                <h3>{remote.Name}</h3>
                <p>
                  This removes the administrator key from this Mac. It leaves
                  services, recipient access and the host’s pairing record
                  intact. You’ll need a new invitation to manage this host
                  again.
                </p>
              </>
            )}
            {(action === "edit" || action === "add") && (
              <>
                <label>
                  Service name
                  <input
                    disabled={busy || action === "edit"}
                    required
                    autoFocus
                    maxLength={96}
                    value={Name}
                    onChange={(e) => update({ Name: e.target.value })}
                    placeholder="Dev server"
                  />
                </label>
                <label>
                  Protocol
                  <select
                    disabled={busy}
                    value={Kind}
                    onChange={(e) =>
                      update({ Kind: e.target.value, Target: "" })
                    }
                  >
                    <option value="http">HTTP / HTTPS</option>
                    <option value="tcp">TCP</option>
                  </select>
                </label>
                <label>
                  {web ? "Web origin" : "Host and port"}
                  <input
                    disabled={busy}
                    required
                    spellCheck={false}
                    value={Target}
                    onChange={(e) => update({ Target: e.target.value })}
                    placeholder={
                      web ? "http://127.0.0.1:3000" : "127.0.0.1:5432"
                    }
                  />
                </label>
                <p>
                  {web
                    ? "Use the base URL without a path."
                    : "Use a fixed address reachable from this Mac."}{" "}
                  {remote
                    ? "Use 127.0.0.1 or [::1] on the remote host. Save first, then select the service to test it."
                    : "Adding a service keeps it private until you share it."}
                </p>
              </>
            )}
            {(action === "share" ||
              action === "details" ||
              action === "delete") && (
              <div className="host-target">
                {badge(service)}
                <div>
                  <strong>{Name}</strong>
                  <code>{Target}</code>
                </div>
              </div>
            )}
            {action === "share" && (
              <>
                <label>
                  Host name shown to recipient
                  <input
                    disabled={busy}
                    required
                    maxLength={96}
                    value={host}
                    onChange={(e) => setHost(e.target.value)}
                  />
                </label>
                <label>
                  Recipient label
                  <input
                    disabled={busy}
                    required
                    autoFocus
                    maxLength={96}
                    value={label}
                    placeholder="Alice’s laptop"
                    onChange={(e) => setLabel(e.target.value)}
                  />
                </label>
                <label>
                  Link expires in
                  <select
                    disabled={busy}
                    value={expiry}
                    onChange={(e) => setExpiry(e.target.value)}
                  >
                    <option value="15m">15 minutes</option>
                    <option value="1h">1 hour</option>
                    <option value="24h">24 hours</option>
                    <option value="168h">7 days</option>
                  </select>
                </label>
                <p>
                  The label is for your records. Anyone with the link can use it
                  once. Access lasts until you revoke it.
                </p>
              </>
            )}
            {action === "link" && link && (
              <>
                <p>
                  {Name} · {label} ·{" "}
                  {busy && !pending
                    ? "Preparing invitation…"
                    : pending?.Phase === "failed"
                      ? "Announcement failed. Cancel this invitation and try again."
                      : ready
                        ? "Ready to send"
                        : redeemed
                          ? "Accepted"
                          : pending
                            ? "Preparing invitation…"
                            : offline
                              ? "Checking status…"
                              : "Invitation no longer pending"}
                </p>
                {pending && (
                  <>
                    {ready && link.QR && (
                      <img
                        className="qr"
                        alt="One-use invitation QR code"
                        src={link.QR}
                      />
                    )}
                    <p>
                      Expires {new Date(link.Expires).toLocaleString()}. Share
                      privately. You can only copy this link before closing this
                      window.
                    </p>
                  </>
                )}
                <div className="buttons">
                  <button type="button" onClick={() => open()}>
                    Done
                  </button>
                  {pending && (
                    <button
                      type="button"
                      disabled={busy || !ready}
                      className="primary"
                      onClick={() =>
                        run(async () => {
                          if (
                            !(await window.runtime.ClipboardSetText(link.Link))
                          )
                            throw Error("Unable to copy invitation");
                          setCopied(true);
                        })
                      }
                    >
                      {copied ? (
                        <>
                          <Check />
                          Copied
                        </>
                      ) : (
                        <>
                          <Copy />
                          Copy link
                        </>
                      )}
                    </button>
                  )}
                </div>
              </>
            )}
            {action === "delete" && (
              <p>
                Remove this saved service from Peerway? The application running
                on this Mac will keep running.
              </p>
            )}
            {(action === "cancel" || action === "revoke") && grant && (
              <>
                <h3>
                  {grant.Name} · {selected}
                </h3>
                <code>
                  {grant.Target} · {grant.ID}
                </code>
                <p>
                  {action === "cancel"
                    ? "This unused link and QR code will stop working."
                    : "This closes the recipient’s active connections. They’ll need a new invitation to reconnect."}
                </p>
              </>
            )}
            {action === "details" && (
              <>
                <p>
                  To change the target, revoke existing access and cancel
                  pending invitations, then choose Edit.
                </p>
                <div className="buttons">
                  <button
                    type="button"
                    disabled={busy}
                    className="danger"
                    onClick={() => open("delete", service)}
                  >
                    <Trash2 />
                    Remove…
                  </button>
                  <button
                    type="button"
                    className="outline"
                    disabled={busy}
                    onClick={test}
                  >
                    Test
                  </button>
                  <button
                    type="button"
                    className="outline"
                    disabled={busy}
                    onClick={() => open("edit", service)}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="primary"
                    disabled={busy}
                    onClick={() => open("share", service)}
                  >
                    Share
                  </button>
                </div>
              </>
            )}
            {(action === "edit" ||
              action === "add" ||
              action === "share" ||
              destructive) && (
              <div className="buttons">
                {!remote && (action === "edit" || action === "add") && (
                  <button
                    type="button"
                    className="outline test"
                    onClick={test}
                    disabled={busy || !Target.trim()}
                  >
                    Test
                  </button>
                )}
                <button type="button" disabled={busy} onClick={() => open()}>
                  {action === "cancel" ? "Keep invitation" : "Cancel"}
                </button>
                <button
                  type="submit"
                  disabled={busy}
                  className={destructive ? "red" : "primary"}
                >
                  {busy
                    ? "Working…"
                    : action === "edit"
                      ? "Save changes"
                      : action === "forget"
                        ? "Forget host"
                        : action === "add"
                          ? "Add service"
                          : action === "share"
                            ? "Create invitation"
                            : action === "delete"
                              ? "Remove service"
                              : action === "cancel"
                                ? "Cancel invitation"
                                : "Revoke access"}
                </button>
              </div>
            )}
            {result && (
              <p className="result" role="status">
                {result}
              </p>
            )}
            {issue && (
              <p className="error" role="alert">
                {issue}
              </p>
            )}
          </form>
        )}
      </dialog>
    </>
  );
}
