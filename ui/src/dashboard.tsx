import * as React from 'react';
import { AppEntry, appLink, clusterOf, useFleet } from './api';
import { Gauge, LevelBar, Meter, Note, PodsChart, sumHistory } from './charts';
import { headline, Root, StatusIcon } from './components';
import { isFiltered, noFilters, Select, textMatches, useFilters } from './filters';
import { Level, LEVELS, LEVEL_ORDER, STATUS } from './styles';
import { Scaler, Status } from './types';

interface Row {
  e: AppEntry;
  s: Scaler;
}

// Cluster name as the backend resolves it (Argo CD's cluster name).
const clusterName = (e: AppEntry): string => e.data?.cluster || clusterOf(e.app);
const keyOf = ({ e, s }: Row) => `${e.app.metadata.namespace}/${e.app.metadata.name}/${s.ref.kind}/${s.ref.namespace}/${s.ref.name}`;
const levelOf = (s: Scaler) => STATUS[s.status].level;
const uniq = (xs: Array<string | undefined>) => Array.from(new Set(xs.filter((x): x is string => !!x))).sort();

const CAUSES: Record<string, string> = {
  'trigger-failing': 'Trigger unreadable',
  'auth-missing': 'Credentials missing',
  'target-missing': 'Workload missing',
  'metrics-failing': 'No metrics',
  'cannot-scale': "Can't scale",
  'two-scalers': 'Two autoscalers',
  'git-conflict': 'Git sets replicas',
  'git-conflict-on-sync': 'Sync resets replicas',
  'at-max': 'Maximum reached',
  paused: 'Paused',
};
const hasCause = (s: Scaler, code: string) => s.findings.some((f) => f.code === code);

const STATUS_ORDER: Status[] = ['failing', 'fallback', 'conflict', 'maxed', 'paused', 'healthy', 'pending', 'idle'];
const byUrgency = (a: Row, b: Row) => STATUS_ORDER.indexOf(a.s.status) - STATUS_ORDER.indexOf(b.s.status) || keyOf(a).localeCompare(keyOf(b));

const LEVEL_NAMES = Object.fromEntries(LEVEL_ORDER.map((l) => [l, LEVELS[l].label]));

const CARDS = 12;

// Left navigation page: the autoscalers of every application the user can see.
export const GlobalScaling = () => {
  const fleet = useFleet();
  const [f, change] = useFilters();
  const [allCards, setAllCards] = React.useState(false);
  const [showWithout, setShowWithout] = React.useState(false);

  const apps = fleet.entries.filter((e) => (!f.cluster || clusterName(e) === f.cluster) && (!f.project || e.app.spec.project === f.project) && (!f.app || e.app.metadata.name === f.app));
  // The summary describes this; level and cause then choose from it.
  const base: Row[] = apps
    .flatMap((e) => (e.data?.scalers || []).map((s) => ({ e, s })))
    .filter(({ s }) => !f.namespace || s.ref.namespace === f.namespace)
    .filter(({ e, s }) => textMatches(f.q, e.app.metadata.name, s.ref.name, s.ref.namespace, s.target?.name, STATUS[s.status].label, ...s.triggers.flatMap((t) => [t.type, t.name])));
  const rows = base.filter(({ s }) => (!f.level || levelOf(s) === f.level) && (!f.cause || hasCause(s, f.cause))).sort(byUrgency);
  const urgent = rows.filter(({ s }) => ['critical', 'warning'].includes(levelOf(s)));
  const fine = rows.filter(({ s }) => !['critical', 'warning'].includes(levelOf(s)));

  const counts: Record<Level, number> = { critical: 0, warning: 0, good: 0, quiet: 0 };
  base.forEach(({ s }) => counts[levelOf(s)]++);
  const bad = counts.critical + counts.warning;
  const causes = Object.keys(CAUSES)
    .map((code) => ({ code, n: base.filter(({ s }) => hasCause(s, code)).length }))
    .filter((c) => c.n > 0)
    .sort((a, b) => b.n - a.n);

  // Only what an HPA counts, so that the number and the graph agree. Paused and
  // broken ScaledObjects have none.
  const driven = base.filter(({ s }) => s.hpa);
  const history = sumHistory(uniq(driven.map(({ e }) => clusterName(e))).map((c) => driven.filter(({ e }) => clusterName(e) === c).map(({ s }) => s.history || [])));
  const pods = history.length ? history[history.length - 1].n : driven.reduce((n, { s }) => n + (s.current || 0), 0);
  const short = base.filter(({ s }) => s.status === 'maxed').reduce((n, { s }) => n + Math.max(0, (s.triggers.find((t) => t.deciding)?.wants || 0) - s.max), 0);

  const failed = apps.filter((e) => e.error);
  const without = apps.filter((e) => e.data && e.data.scalers.length === 0 && textMatches(f.q, e.app.metadata.name));
  const clusters = uniq(fleet.entries.map(clusterName));
  // Where an autoscaler is; the cluster only matters if there are several.
  const place = (e: AppEntry) => e.app.metadata.name + (clusters.length > 1 ? ` on ${clusterName(e)}` : '');
  const first = fleet.entries.length === 0 || (base.length === 0 && fleet.loading);

  return (
    <Root>
      <div className='kda-page'>
        <div className='kda-top'>
          <h3>Autoscaling</h3>
          <button className='kda-btn' onClick={fleet.reload} title={fleet.updatedAt && `Updated ${fleet.updatedAt.toLocaleTimeString()}`}>
            <i className={'fa ' + (fleet.loading ? 'fa-circle-notch fa-spin' : 'fa-redo')} aria-label='Refresh' />
          </button>
        </div>

        <div className='kda-filters'>
          <Select label='clusters' value={f.cluster} options={clusters} onChange={(cluster) => change({ cluster })} />
          <Select label='projects' value={f.project} options={uniq(fleet.entries.map((e) => e.app.spec.project))} onChange={(project) => change({ project })} />
          <Select label='applications' value={f.app} options={uniq(fleet.entries.map((e) => e.app.metadata.name))} onChange={(app) => change({ app })} />
          <Select label='namespaces' value={f.namespace} options={uniq(fleet.entries.flatMap((e) => (e.data?.scalers || []).map((s) => s.ref.namespace)))} onChange={(namespace) => change({ namespace })} />
          <Select label='states' value={f.level} options={LEVEL_ORDER} names={LEVEL_NAMES} onChange={(level) => change({ level })} />
          <input className='kda-input' type='search' aria-label='Search' placeholder='Search' value={f.q} onChange={(e) => change({ q: e.target.value })} />
          {isFiltered(f) && (
            <button className='kda-btn' onClick={() => change(noFilters)}>
              Clear
            </button>
          )}
        </div>

        {fleet.error && <div className='kda-panel kda-empty'>{fleet.error.message}</div>}
        {failed.length > 0 && (
          <p title={failed.map((e) => `${e.app.metadata.name}: ${e.error!.message}`).join('\n')}>
            <Note {...LEVELS.critical} text={`Could not read ${failed.length === 1 ? failed[0].app.metadata.name : `${failed.length} applications`}: ${failed[0].error!.message}`} />
          </p>
        )}

        {base.length === 0 && !fleet.error && <div className='kda-panel kda-empty'>{first && fleet.loading ? 'Loading…' : isFiltered(f) ? 'No autoscaler matches the filters.' : 'None of your applications has an autoscaler.'}</div>}

        {base.length > 0 && (
          <div className='kda-grid kda-summary'>
            <div className='kda-panel'>
              <p className='kda-panel__t'>Autoscalers</p>
              <div className='kda-hero'>
                {bad || base.length}
                <small>{bad ? `of ${base.length} need you` : 'all fine'}</small>
              </div>
              <LevelBar counts={counts} selected={f.level} onSelect={(l) => change({ level: f.level === l ? '' : l })} />
            </div>
            {causes.length > 0 && (
              <div className='kda-panel kda-causes'>
                <p className='kda-panel__t'>What is wrong</p>
                {causes.slice(0, 5).map((c) => (
                  <button key={c.code} aria-pressed={f.cause === c.code} onClick={() => change({ cause: f.cause === c.code ? '' : c.code })}>
                    <span>{CAUSES[c.code]}</span>
                    <span className='kda-bar'>
                      <i style={{ width: `calc((100% - 30px) * ${c.n / causes[0].n})` }} />
                      {c.n}
                    </span>
                  </button>
                ))}
              </div>
            )}
            <div className='kda-panel'>
              <p className='kda-panel__t'>
                Pods run by autoscalers
                {short > 0 && (
                  <span style={{ float: 'right', color: 'var(--kda-ink)' }} title='More pods than the maximum allows are asked for'>
                    <Note icon={LEVELS.warning.icon} color={LEVELS.warning.color} text={`${short} short`} />
                  </span>
                )}
              </p>
              <div style={{ display: 'flex', gap: 16, alignItems: 'flex-start' }}>
                <span style={{ fontSize: 28, fontWeight: 500, lineHeight: 1.1 }}>{pods}</span>
                <div style={{ flex: 1, minWidth: 0 }}>
                  <PodsChart points={history} height={118} />
                </div>
              </div>
            </div>
          </div>
        )}

        {urgent.length > 0 && (
          <>
            <h4 className='kda-h'>
              Needs you <span>{urgent.length}</span>
            </h4>
            <div className='kda-grid kda-cards'>
              {urgent.slice(0, allCards ? undefined : CARDS).map((r) => (
                <a key={keyOf(r)} className='kda-panel kda-card' href={appLink(r.e.app)}>
                  <Gauge s={r.s} />
                  <div style={{ minWidth: 0 }}>
                    <div className='kda-card__h'>{headline(r.s)}</div>
                    <div className='kda-card__n' title={`${r.s.target?.name || r.s.ref.name} in ${place(r.e)}`}>
                      <StatusIcon status={r.s.status} /> {r.s.target?.name || r.s.ref.name}
                    </div>
                    <div className='kda-card__n'>{place(r.e)}</div>
                  </div>
                </a>
              ))}
            </div>
            {urgent.length > CARDS && !allCards && (
              <button className='kda-btn' style={{ marginBottom: 24 }} onClick={() => setAllCards(true)}>
                Show all {urgent.length}
              </button>
            )}
          </>
        )}

        {fine.length > 0 && (
          <>
            <h4 className='kda-h'>
              Fine <span>{fine.length}</span>
            </h4>
            <div className='kda-panel kda-grid kda-rows'>
              {fine.map((r) => (
                <a key={keyOf(r)} className='kda-row' href={appLink(r.e.app)} title={`${headline(r.s)}, in ${place(r.e)}`}>
                  <StatusIcon status={r.s.status} />
                  <span>
                    <b>{r.s.target?.name || r.s.ref.name}</b> <span className='kda__2'>{headline(r.s)}</span>
                  </span>
                  <Meter s={r.s} />
                  <span className='kda-num'>
                    {r.s.current ?? '?'} <span className='kda__2'>/ {r.s.max}</span>
                  </span>
                </a>
              ))}
            </div>
          </>
        )}

        {without.length > 0 && !f.namespace && !f.level && !f.cause && (
          <>
            <button className='kda-more' style={{ padding: 0 }} aria-expanded={showWithout} onClick={() => setShowWithout(!showWithout)}>
              {without.length === 1 ? '1 application has' : `${without.length} applications have`} no autoscaler
            </button>
            {showWithout && (
              <p>
                {without.map((e, i) => (
                  <React.Fragment key={`${e.app.metadata.namespace}/${e.app.metadata.name}`}>
                    {i > 0 && ', '}
                    <a href={appLink(e.app)}>{e.app.metadata.name}</a>
                  </React.Fragment>
                ))}
              </p>
            )}
          </>
        )}
      </div>
    </Root>
  );
};
