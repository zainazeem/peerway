export type Share = {
  ID: string;
  Host: string;
  Name: string;
  Endpoint: string;
  Phase: string;
  Path: string;
  SetupMS: number;
  Retries: number;
  RetryMS: number;
  HTTP: boolean;
};
export type ManagedHost = { ID: string; Name: string; Phase: string };
export type Library = {
  Hosts: ManagedHost[];
  Shares: Share[];
  Version: string;
  Online: boolean;
  Bootstrapped: boolean;
};
export type Preview = {
  Host: string;
  Service: string;
  Kind: string;
  Expires: string;
};
declare global {
  interface Window {
    go: {
      agent: { LocalHost: HostAPI; Controller: ControllerAPI };
      main: {
        Bridge: {
          Library(): Promise<Library>;
          Login(): Promise<boolean>;
          SetLogin(enabled: boolean): Promise<void>;
          TakeInvitation(): Promise<string>;
          Preview(uri: string): Promise<Preview>;
          Join(uri: string): Promise<void>;
          Open(id: string): Promise<void>;
          Remove(id: string): Promise<void>;
          Connect(id: string): Promise<void>;
        };
      };
    };
    runtime: { ClipboardSetText(value: string): Promise<boolean> };
  }
}
export const agent = () => window.go.main.Bridge;

export type Service = { Name: string; Target: string; Kind: string };
export type Grant = {
  Name: string;
  Target: string;
  ID: string;
  Label: string;
  Phase: string;
  Expires: number;
};
export type Dashboard = {
  Version: string;
  Uptime: string;
  MappingLimit?: number;
  MappingLocked?: boolean;
  Services: Service[];
  Shares: Grant[];
  Invitations: Grant[];
};
export type Invitation = {
  ID: string;
  Link: string;
  QR: string;
  Expires: string;
};
type HostAPI = {
  Snapshot(): Promise<Dashboard>;
  SetMappingLimit(limit: number): Promise<void>;
  Test(kind: string, target: string, name?: string): Promise<string>;
  Add(name: string, kind: string, target: string): Promise<void>;
  Update(
    name: string,
    old: string,
    kind: string,
    target: string,
  ): Promise<void>;
  Delete(name: string, target: string): Promise<void>;
  Invite(
    name: string,
    target: string,
    host: string,
    label: string,
    expires: string,
  ): Promise<Invitation>;
  Cancel(id: string): Promise<void>;
  Revoke(id: string): Promise<void>;
};
export const local = () => window.go.agent.LocalHost;

type ControllerAPI = {
  Preview(uri: string): Promise<{ Host: string; Expires: string }>;
  Pair(uri: string): Promise<string>;
  Forget(id: string): Promise<void>;
  Test(id: string, name: string, kind: string, target: string): Promise<string>;
} & {
  [K in Exclude<keyof HostAPI, "Test">]: (
    id: string,
    ...args: Parameters<HostAPI[K]>
  ) => ReturnType<HostAPI[K]>;
};
export const controller = () => window.go.agent.Controller;
export function hostAPI(remote?: ManagedHost): HostAPI {
  if (!remote) return local();
  const c = controller(),
    id = remote.ID;
  return {
    Snapshot: () => c.Snapshot(id),
    SetMappingLimit: (limit) => c.SetMappingLimit(id, limit),
    Test: (kind, target, name = "") => c.Test(id, name, kind, target),
    Add: (...args) => c.Add(id, ...args),
    Delete: (...args) => c.Delete(id, ...args),
    Update: (...args) => c.Update(id, ...args),
    Invite: (...args) => c.Invite(id, ...args),
    Cancel: (...args) => c.Cancel(id, ...args),
    Revoke: (...args) => c.Revoke(id, ...args),
  };
}
