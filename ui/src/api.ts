import * as React from 'react';
import { Application, ResourceRef, StatusResponse } from './types';

const EXTENSION = 'keda';
export const VIEW = 'Autoscaling'; // title of the application view
const REFRESH_MS = 30_000;
// Parallel proxy calls when scanning every application. The backend serves
// them from memory; the limit protects argocd-server.
const FLEET_CONCURRENCY = 8;
const FLEET_REFRESH_MS = 60_000;
// While scanning, re-render at most this often.
const PUBLISH_MS = 300;

export class ApiError extends Error {
  constructor(message: string, public status: number) {
    super(message);
  }
}

// Resolve against <base href> so Argo CD served under a sub path still works.
export function argoURL(path: string): URL {
  return new URL(path.replace(/^\//, ''), document.baseURI);
}

async function call<T>(url: URL, init: RequestInit = {}): Promise<T> {
  const res = await fetch(url.toString(), { credentials: 'same-origin', ...init });
  if (!res.ok) {
    let msg = '';
    const text = await res.text().catch(() => '');
    try {
      msg = JSON.parse(text).error || '';
    } catch {
      msg = text.trim(); // Argo CD's own errors are plain text
    }
    if ((res.status === 401 || res.status === 403) && !msg) {
      msg = `Permission denied. Your Argo CD role needs "extensions, invoke, ${EXTENSION}".`;
    }
    throw new ApiError(msg || `HTTP ${res.status}`, res.status);
  }
  return res.json();
}

// Argo CD authorizes every proxy call through an application the user can read.
function appHeaders(app: Application): Record<string, string> {
  return {
    'Argocd-Application-Name': `${app.metadata.namespace || 'argocd'}:${app.metadata.name}`,
    'Argocd-Project-Name': app.spec.project || 'default',
  };
}

function statusURL(resource?: ResourceRef, replicas: string[] = []): URL {
  const url = argoURL(`extensions/${EXTENSION}/api/v1/status`);
  if (resource) {
    url.searchParams.set('group', resource.group);
    url.searchParams.set('kind', resource.kind);
    url.searchParams.set('namespace', resource.namespace || '');
    url.searchParams.set('name', resource.name);
  }
  replicas.forEach((r) => url.searchParams.append('replicas', r));
  return url;
}

// spec.replicas of a workload's desired manifest, as a "replicas" parameter
// for the backend. Argo CD answers with the user's own rights.
async function desiredReplicas(app: Application, r: ResourceRef): Promise<string | undefined> {
  const url = argoURL(`api/v1/applications/${app.metadata.name}/managed-resources`);
  url.searchParams.set('appNamespace', app.metadata.namespace || 'argocd');
  (['group', 'kind', 'namespace', 'name'] as const).forEach((k) => url.searchParams.set(k, r[k] || ''));
  const body = await call<{ items?: Array<Partial<ResourceRef> & { targetState?: string }> }>(url);
  const item = (body.items || []).find((i) => i.kind === r.kind && i.name === r.name && (i.group || '') === r.group);
  const manifest = JSON.parse(item?.targetState || 'null');
  if (!manifest) return undefined;
  return `${r.group}/${r.kind}/${r.namespace}/${r.name}=${manifest.spec?.replicas ?? ''}`;
}

export async function fetchStatus(app: Application, resource?: ResourceRef): Promise<StatusResponse> {
  const headers = appHeaders(app);
  const status = await call<StatusResponse>(statusURL(resource), { headers });
  // With server-side apply the live object does not say whether Git sets
  // replicas: look it up in the desired manifest and ask again.
  const targets = new Map<string, ResourceRef>();
  status.scalers.forEach((s) => s.target && s.git.state === 'unknown' && targets.set(JSON.stringify(s.target), s.target));
  if (targets.size === 0) return status;
  const found = await Promise.all([...targets.values()].map((t) => desiredReplicas(app, t).catch(() => undefined)));
  const replicas = found.filter((x): x is string => !!x);
  return replicas.length ? call(statusURL(resource, replicas), { headers }) : status;
}

// Applications the current user can see (Argo CD applies RBAC), minimal fields.
export async function fetchApplications(): Promise<Application[]> {
  const url = argoURL('api/v1/applications');
  url.searchParams.set('fields', 'items.metadata.name,items.metadata.namespace,items.spec.project,items.spec.destination');
  const body = await call<{ items: Application[] | null }>(url);
  return (body.items || []).sort((a, b) => a.metadata.name.localeCompare(b.metadata.name));
}

// Opens the application in this extension's view.
export function appLink(app: Application): string {
  const url = argoURL(`applications/${app.metadata.namespace || 'argocd'}/${app.metadata.name}`);
  url.searchParams.set('view', VIEW);
  return url.toString();
}

export interface Loaded<T> {
  data?: T;
  error?: Error;
  loading: boolean;
  updatedAt?: Date;
  reload: () => void;
}

// Loads something for a key and refreshes it every REFRESH_MS while mounted.
function usePolling<T>(key: string, load: () => Promise<T>): Loaded<T> {
  const [state, setState] = React.useState<Omit<Loaded<T>, 'reload'>>({ loading: true });
  const [tick, setTick] = React.useState(0);
  // Switching to another app or resource must not show the previous one's
  // data while the new one loads.
  const shownKey = React.useRef(key);
  if (shownKey.current !== key) {
    shownKey.current = key;
    setState({ loading: true });
  }
  React.useEffect(() => {
    let cancelled = false;
    const run = () => {
      setState((s) => (s.loading ? s : { ...s, loading: true }));
      load().then(
        (data) => !cancelled && setState({ data, loading: false, updatedAt: new Date() }),
        (error) => !cancelled && setState((s) => ({ data: s.data, updatedAt: s.updatedAt, error, loading: false })),
      );
    };
    run();
    const timer = window.setInterval(run, REFRESH_MS);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, tick]);
  return { ...state, reload: () => setTick((t) => t + 1) };
}

export function useStatus(app: Application, resource?: ResourceRef): Loaded<StatusResponse> {
  const key = JSON.stringify([app.metadata.namespace, app.metadata.name, resource]);
  return usePolling(key, () => fetchStatus(app, resource));
}

export interface AppEntry {
  app: Application;
  data?: StatusResponse;
  error?: Error;
}

export interface FleetState {
  entries: AppEntry[];
  total: number;
  done: number;
  loading: boolean;
  error?: Error; // listing applications failed
  updatedAt?: Date;
  reload: () => void;
}

// Destination of an application, as one string per cluster.
export function clusterOf(app: Application): string {
  const d = app.spec.destination || {};
  return d.name || d.server || '';
}

// Autoscaling of every application the user can see. One proxy call per
// application keeps Argo CD's per-application RBAC in force.
export function useFleet(): FleetState {
  const [state, setState] = React.useState<Omit<FleetState, 'reload'>>({ entries: [], total: 0, done: 0, loading: true });
  const [tick, setTick] = React.useState(0);
  const prev = React.useRef<AppEntry[]>([]);
  prev.current = state.entries;

  React.useEffect(() => {
    let cancelled = false;
    setState((s) => ({ ...s, loading: true, error: undefined }));
    (async () => {
      let apps: Application[];
      try {
        apps = await fetchApplications();
      } catch (error: any) {
        // Keep what is on the screen: the next refresh may work.
        if (!cancelled) setState((s) => ({ ...s, loading: false, error }));
        return;
      }
      const previous = new Map(prev.current.map((e) => [`${e.app.metadata.namespace}/${e.app.metadata.name}`, e]));
      const entries: AppEntry[] = apps.map((app) => {
        const p = previous.get(`${app.metadata.namespace}/${app.metadata.name}`);
        return p?.data ? { app, data: p.data } : { app };
      });
      let next = 0;
      let done = 0;
      let lastPublish = 0;
      let pending: number | undefined;
      const publishNow = () => {
        lastPublish = Date.now();
        pending = undefined;
        if (!cancelled) setState({ entries: [...entries], total: apps.length, done, loading: done < apps.length, updatedAt: new Date() });
      };
      const publish = () => {
        if (done >= apps.length) {
          window.clearTimeout(pending);
          publishNow();
        } else if (pending === undefined) {
          pending = window.setTimeout(publishNow, Math.max(0, PUBLISH_MS - (Date.now() - lastPublish)));
        }
      };
      publishNow();
      const worker = async () => {
        while (next < apps.length && !cancelled) {
          const i = next++;
          try {
            entries[i] = { app: apps[i], data: await fetchStatus(apps[i]) };
          } catch (error: any) {
            entries[i] = { app: apps[i], error };
          }
          done++;
          publish();
        }
      };
      await Promise.all(Array.from({ length: Math.min(FLEET_CONCURRENCY, apps.length) }, worker));
      publishNow();
    })();
    return () => {
      cancelled = true;
    };
  }, [tick]);

  // Keep the dashboard current while someone looks at it.
  const idle = !state.loading;
  React.useEffect(() => {
    if (!idle) return;
    const timer = window.setInterval(() => !document.hidden && setTick((t) => t + 1), FLEET_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [idle]);

  return { ...state, reload: () => setTick((t) => t + 1) };
}
