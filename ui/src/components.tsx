import * as React from 'react';
import { Loaded } from './api';
import { Asks, Gauge, PodsChart } from './charts';
import { LEVELS, STATUS, colorOf, Styles } from './styles';
import { Finding, Scaler, Status, StatusResponse } from './types';

// "3m ago", "2h ago", "5d ago".
export function ago(iso?: string): string {
  if (!iso) return '';
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  return (s < 60 ? `${Math.floor(s)}s` : s < 3600 ? `${Math.floor(s / 60)}m` : s < 86400 ? `${Math.floor(s / 3600)}h` : `${Math.floor(s / 86400)}d`) + ' ago';
}

export const StatusIcon = ({ status }: { status: Status }) => (
  <i className={'fa ' + STATUS[status].icon} style={{ color: colorOf(status) }} title={STATUS[status].label} role='img' aria-label={STATUS[status].label} />
);

export const Loading = ({ state, children }: { state: Loaded<unknown>; children: () => React.ReactNode }) => {
  if (state.data) return <>{children()}</>;
  if (state.error) return <div className='kda-error'>{state.error.message}</div>;
  return <div className='kda__2'>Loading…</div>;
};

export const kindLabel = (kind: string) => (kind === 'HorizontalPodAutoscaler' ? 'HPA' : kind);

const finding = (s: Scaler, ...codes: string[]) => s.findings.find((f) => codes.includes(f.code));
const deciding = (s: Scaler) => s.triggers.find((t) => t.deciding);

// The state in a few words.
export function headline(s: Scaler): string {
  const unreadable = (s.triggers.find((t) => t.failing) || s.triggers[0])?.type || 'trigger';
  const top = deciding(s);
  switch (s.status) {
    case 'failing':
      if (finding(s, 'target-missing')) return 'Workload is missing';
      if (finding(s, 'auth-missing')) return `No credentials for ${s.triggers.find((t) => t.auth)?.type || 'a trigger'}`;
      if (finding(s, 'metrics-failing')) return 'No metrics';
      if (finding(s, 'cannot-scale')) return "Can't scale the workload";
      return `Can't read ${unreadable}`;
    case 'fallback':
      return `Can't read ${unreadable}, holds ${s.fallbackReplicas}`;
    case 'conflict':
      return finding(s, 'two-scalers') ? 'Two autoscalers disagree' : `Git keeps saying ${s.git.replicas}`;
    case 'maxed':
      return (top?.wants || 0) > s.max ? `Wants ${top!.wants}, may have ${s.max}` : `At its maximum of ${s.max}`;
    case 'paused':
      return `Paused at ${s.current ?? '?'}`;
    case 'pending':
      return 'Starting up';
    case 'idle':
      return 'Asleep, no work';
  }
  if (!s.target) return s.current === 1 ? '1 Job running' : `${s.current ?? '?'} Jobs running`;
  return top ? `Follows ${top.name || top.type}` : 'Waiting for metrics';
}

const Snippet = ({ text }: { text: string }) => {
  const [copied, setCopied] = React.useState(false);
  const copy = () =>
    navigator.clipboard.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    });
  return (
    <div className='kda-pre'>
      {/* The clipboard needs https (or localhost). */}
      {window.isSecureContext && (
        <button className='kda-btn' onClick={copy}>
          {copied ? 'Copied' : 'Copy'}
        </button>
      )}
      {text.trimEnd()}
    </div>
  );
};

const LEVEL_OF = { error: LEVELS.critical, warning: LEVELS.warning, info: { ...LEVELS.quiet, icon: 'fa-info-circle' } };

// A problem: its title, and on demand its cause and fix.
const Problem = ({ f, status }: { f: Finding; status: Status }) => {
  const [open, setOpen] = React.useState(false);
  // Never louder than the autoscaler's own state.
  const level = LEVEL_OF[f.severity === 'error' && STATUS[status].level !== 'critical' ? 'warning' : f.severity];
  return (
    <div className='kda-problem'>
      <button className='kda-problem__t' aria-expanded={open} onClick={() => setOpen(!open)}>
        <i className={'fa ' + level.icon} style={{ color: level.color }} />
        {f.title}
        <em>{open ? 'Close' : f.fix ? 'How to fix' : 'More'}</em>
      </button>
      {open && (
        <>
          {f.detail && <p className='kda__2'>{f.detail}</p>}
          {f.fix && <p>{f.fix}</p>}
          {f.snippet && <Snippet text={f.snippet} />}
        </>
      )}
    </div>
  );
};

const GIT: Partial<Record<Scaler['git']['state'], string>> = {
  free: 'leaves replicas to the autoscaler',
  conflict: 'sets replicas too',
  ignored: 'sets replicas, Argo CD ignores it',
  unknown: 'unknown',
};

const Details = ({ s }: { s: Scaler }) => {
  const facts: Array<[string, React.ReactNode]> = [
    [kindLabel(s.ref.kind), `${s.ref.namespace}/${s.ref.name}`],
    ['Workload', s.target && `${s.target.kind} ${s.target.name}`],
    ['Minimum', s.min],
    ['Fallback', s.fallbackReplicas !== undefined && `${s.fallbackReplicas} pods`],
    ['Formula', s.formula],
    ['Checks every', s.pollingInterval && `${s.pollingInterval}s`],
    ['To zero after', s.min === 0 && s.cooldownPeriod && `${s.cooldownPeriod}s`],
    ['Last scaled', ago(s.lastScale)],
    ['Last active', ago(s.lastActive)],
    ['Git', GIT[s.git.state]],
  ];
  return (
    <div className='kda-details'>
      <div>
        <h4>Settings</h4>
        <div className='kda-kv'>
          {facts
            .filter(([, v]) => v || v === 0)
            .map(([k, v]) => (
              <React.Fragment key={k}>
                <span>{k}</span>
                <span>{v}</span>
              </React.Fragment>
            ))}
        </div>
      </div>
      {s.triggers.map((t, i) => (
        <div key={i}>
          <h4>
            {t.type} {t.name && <span className='kda__2'>{t.name}</span>}
          </h4>
          <div className='kda-kv'>
            {t.current !== undefined && (
              <>
                <span>now</span>
                <span>
                  {t.current} {t.unit}
                </span>
              </>
            )}
            {t.target && (
              <>
                <span>target</span>
                <span>
                  {t.target} {t.unit}
                </span>
              </>
            )}
            {t.auth && (
              <>
                <span>credentials</span>
                <span>{t.auth}</span>
              </>
            )}
            {Object.entries(t.metadata || {})
              .sort(([a], [b]) => a.localeCompare(b))
              .map(([k, v]) => (
                <React.Fragment key={k}>
                  <span>{k}</span>
                  <span className='kda__mono'>{v}</span>
                </React.Fragment>
              ))}
          </div>
        </div>
      ))}
      {s.events.length > 0 && (
        <div style={{ gridColumn: '1 / -1' }}>
          <h4>Recent events</h4>
          <div className='kda-kv'>
            {s.events.map((e, i) => (
              <React.Fragment key={i}>
                <span title={e.time && new Date(e.time).toLocaleString()}>{ago(e.time)}</span>
                <span>
                  {e.message}
                  {(e.count || 0) > 1 && <span className='kda__2'> ({e.count} times)</span>}
                </span>
              </React.Fragment>
            ))}
          </div>
        </div>
      )}
      {s.conditions.length > 0 && (
        <div style={{ gridColumn: '1 / -1' }}>
          <h4>Conditions</h4>
          <div className='kda-kv'>
            {s.conditions.map((c, i) => (
              <React.Fragment key={i}>
                <span>
                  {c.type}: {c.status}
                </span>
                <span>{c.message || c.reason || '–'}</span>
              </React.Fragment>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};

// One autoscaler, in full.
export const ScalerPanel = ({ s }: { s: Scaler }) => {
  const [details, setDetails] = React.useState(false);
  return (
    <section className='kda-panel kda-scaler'>
      <div className='kda-scaler__head'>
        <StatusIcon status={s.status} />
        <h3>{headline(s)}</h3>
        <span className='kda__2'>
          {s.target?.name || s.ref.name}
          {!s.managed && ', autoscaler is not part of this application'}
        </span>
      </div>
      <div className='kda-scaler__body'>
        <div>
          <p className='kda-panel__t'>{s.target ? 'Pods now' : 'Jobs now'}</p>
          <Gauge s={s} size={160} />
        </div>
        {s.hpa && (
          <div>
            <p className='kda-panel__t'>Pods over time</p>
            <PodsChart points={s.history} limit={s.max} height={124} />
          </div>
        )}
        {s.triggers.length > 0 && s.target && (
          <div>
            <p className='kda-panel__t'>Pods each trigger asks for{s.triggers.length > 1 && ', the highest wins'}</p>
            <Asks s={s} />
          </div>
        )}
      </div>
      {s.findings.map((f) => (
        <Problem key={f.code + f.title} f={f} status={s.status} />
      ))}
      <button className='kda-more' aria-expanded={details} onClick={() => setDetails(!details)}>
        {details ? 'Hide details' : 'Details'}
      </button>
      {details && <Details s={s} />}
    </section>
  );
};

// The autoscalers of an application (flyout, app view) or of one resource.
export const Scalers = ({ data, empty }: { data: StatusResponse; empty: string }) => (
  <>
    {data.scalers.map((s) => (
      <ScalerPanel key={`${s.ref.kind}/${s.ref.namespace}/${s.ref.name}`} s={s} />
    ))}
    {data.scalers.length === 0 && <div className='kda-panel kda-empty'>{empty}</div>}
  </>
);

// Everything the extension shows stands inside this.
export const Root = ({ children, style }: { children: React.ReactNode; style?: React.CSSProperties }) => (
  <div className='kda' style={style}>
    <Styles />
    {children}
  </div>
);
