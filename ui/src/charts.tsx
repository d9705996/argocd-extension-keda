import * as React from 'react';
import { colorOf, Level, LEVEL_ORDER, LEVELS } from './styles';
import { Point, Scaler, Trigger } from './types';

const plural = (n: number, what: string) => `${n} ${what}${n === 1 ? '' : 's'}`;

// Pods now, as a share of the maximum.
export const Gauge = ({ s, size = 108 }: { s: Scaler; size?: number }) => {
  const r = 44;
  const length = Math.PI * r;
  const arc = `M ${52 - r} 54 A ${r} ${r} 0 0 1 ${52 + r} 54`;
  const share = s.max > 0 ? Math.min(1, (s.current || 0) / s.max) : 0;
  const color = colorOf(s.status);
  return (
    <svg width={size} height={(size * 78) / 104} viewBox='0 0 104 78' role='img' aria-label={`${s.current ?? 'unknown'} of at most ${plural(s.max, s.target ? 'pod' : 'Job')}`} style={{ flex: 'none' }}>
      <path d={arc} fill='none' stroke={color} strokeOpacity={0.2} strokeWidth={9} strokeLinecap='round' />
      {share > 0 && <path d={arc} fill='none' stroke={color} strokeWidth={9} strokeLinecap='round' strokeDasharray={`${share * length} ${length * 2}`} />}
      <text x={52} y={51} textAnchor='middle' style={{ fontSize: 28, fontWeight: 500, fill: 'var(--kda-ink)' }}>
        {s.current ?? '?'}
      </text>
      <text x={52} y={72} textAnchor='middle' style={{ fontSize: 12, fill: 'var(--kda-ink2)' }}>
        max {s.max}
      </text>
    </svg>
  );
};

export const Meter = ({ s }: { s: Scaler }) => {
  const color = colorOf(s.status);
  const share = s.max > 0 ? Math.min(100, (100 * (s.current || 0)) / s.max) : 0;
  return (
    <span className='kda-meter' aria-hidden='true'>
      <i style={{ background: color, opacity: 0.2 }} />
      <i style={{ background: color, right: 'auto', width: `${share}%`, borderRadius: 4 }} />
    </span>
  );
};

// All autoscalers by level; parts and legend filter the page.
export const LevelBar = ({ counts, selected, onSelect }: { counts: Record<Level, number>; selected: string; onSelect: (l: Level) => void }) => {
  const total = LEVEL_ORDER.reduce((n, l) => n + counts[l], 0);
  const shown = LEVEL_ORDER.filter((l) => counts[l] > 0);
  return (
    <>
      <div className='kda-seg'>
        {shown.map((l) => (
          <button
            key={l}
            onClick={() => onSelect(l)}
            title={`${LEVELS[l].label}: ${counts[l]} of ${total}`}
            aria-label={`${LEVELS[l].label}: ${counts[l]} of ${total}`}
            style={{ flex: `${counts[l]} 1 0`, background: LEVELS[l].color, color: l === 'warning' ? '#0b0b0b' : '#fff', opacity: selected && selected !== l ? 0.35 : 1 }}>
            {counts[l] / total >= 0.08 ? counts[l] : ''}
          </button>
        ))}
      </div>
      <div className='kda-legend'>
        {shown.map((l) => (
          <button key={l} aria-pressed={selected === l} onClick={() => onSelect(l)}>
            <i className={'fa ' + LEVELS[l].icon} style={{ color: LEVELS[l].color, marginRight: 6 }} />
            {LEVELS[l].label}
          </button>
        ))}
      </div>
    </>
  );
};

// The pods each trigger asks for, against the maximum. The highest decides.
export const Asks = ({ s }: { s: Scaler }) => {
  const top = Math.max(0, ...s.triggers.map((t) => t.wants || 0));
  const showLimit = top > 0 && s.max <= top * 2;
  const scale = Math.max(top, showLimit ? s.max : 0, 1);
  const width = (n: number) => `calc((100% - 40px) * ${n / scale})`;
  const value = (t: Trigger) => {
    if (t.failing) return <Note icon='fa-times-circle' color='var(--kda-critical)' text="can't be read" />;
    if (t.wants === undefined) return <span className='kda__2'>{s.status === 'idle' ? 'no work' : s.status === 'paused' ? 'not asked' : 'no value'}</span>;
    return (
      <span className='kda-bar' style={{ width: '100%' }} title={`${t.current} now, target ${t.target} ${t.unit}`}>
        <i style={{ width: width(t.wants), opacity: t.deciding ? 1 : 0.45 }} />
        <span style={{ fontWeight: t.deciding ? 500 : 400 }}>{t.wants}</span>
      </span>
    );
  };
  return (
    <div className='kda-asks'>
      {showLimit && (
        <>
          <span />
          <span style={{ position: 'relative', height: 16, fontSize: 11 }} className='kda__2'>
            <span style={{ position: 'absolute', left: width(s.max), transform: s.max / scale > 0.8 ? 'translateX(-100%)' : 'translateX(-50%)', whiteSpace: 'nowrap' }}>max {s.max}</span>
          </span>
        </>
      )}
      {s.triggers.map((t, i) => (
        <React.Fragment key={i}>
          <span className='kda-asks__l' title={t.name ? `${t.type}: ${t.name}` : t.type}>
            {t.name || t.type}
            {t.name && <span className='kda__2'> {t.type}</span>}
          </span>
          <span className='kda-asks__p'>
            {value(t)}
            {showLimit && <span className='kda-limit' style={{ left: width(s.max) }} />}
          </span>
        </React.Fragment>
      ))}
    </div>
  );
};

export const Note = ({ icon, color, text }: { icon: string; color: string; text: string }) => (
  <span>
    <i className={'fa ' + icon} style={{ color, marginRight: 6 }} />
    {text}
  </span>
);

// The sum of several autoscalers' histories, grouped by cluster. It starts where
// the backend knew every cluster: one it started to watch later is no growth.
export function sumHistory(clusters: Point[][][]): Point[] {
  const start = Math.max(0, ...clusters.map((list) => Math.min(...list.filter((p) => p.length).map((p) => p[0].t))).filter(isFinite));
  const changes = clusters
    .flat()
    .flatMap((points) => points.map((p, i) => ({ t: Math.max(p.t, start), d: p.n - (i ? points[i - 1].n : 0) })))
    .sort((a, b) => a.t - b.t);
  const out: Point[] = [];
  let n = 0;
  changes.forEach((c) => {
    n += c.d;
    if (out.length && out[out.length - 1].t === c.t) out[out.length - 1].n = n;
    else out.push({ t: c.t, n });
  });
  return out;
}

function useWidth(): [React.RefObject<HTMLDivElement>, number] {
  const ref = React.useRef<HTMLDivElement>(null);
  const [width, setWidth] = React.useState(0);
  React.useLayoutEffect(() => {
    if (!ref.current) return;
    const observer = new ResizeObserver(([e]) => setWidth(Math.floor(e.contentRect.width)));
    observer.observe(ref.current);
    return () => observer.disconnect();
  }, []);
  return [ref, width];
}

const WINDOW = 3 * 3600;
const duration = (s: number) => (s < 60 ? `${Math.round(s)}s` : s < 5400 ? `${Math.round(s / 60)}m` : `${Math.round(s / 3600)}h`);

// Pods over time: a step line, as the number holds until it changes.
export const PodsChart = ({ points, limit, height = 110 }: { points?: Point[]; limit?: number; height?: number }) => {
  const [ref, width] = useWidth();
  const [hover, setHover] = React.useState<number | undefined>();
  const now = Date.now() / 1000;
  const data = points || [];
  const left = 24;
  const right = 8;
  const top = 8;
  const bottom = height - 18;
  const start = Math.min(data.length ? Math.max(data[0].t, now - WINDOW) : now, now - 60);
  const span = now - start;
  const peak = Math.max(1, ...data.map((p) => p.n));
  const showLimit = limit !== undefined && limit <= peak * 2;
  const yMax = Math.max(peak, showLimit ? limit! : 0);
  const x = (t: number) => left + ((Math.max(t, start) - start) / span) * (width - left - right);
  const y = (n: number) => bottom - (n / yMax) * (bottom - top);

  let line = '';
  data.forEach((p, i) => (line += i ? `H${x(p.t)}V${y(p.n)}` : `M${x(p.t)},${y(p.n)}`));
  line += `H${x(now)}`;
  const last = data[data.length - 1];
  const at = hover === undefined ? undefined : start + ((hover - left) / (width - left - right)) * span;
  const under = at === undefined ? undefined : [...data].reverse().find((p) => p.t <= at) || data[0];

  return (
    <div ref={ref} className='kda-chart' style={{ height }}>
      {data.length === 0 && <span className='kda__2'>No history yet</span>}
      {data.length > 0 && width > 80 && (
        <>
          <svg
            width={width}
            height={height}
            role='img'
            aria-label={`${plural(last.n, 'pod')} now, between ${Math.min(...data.map((p) => p.n))} and ${peak} in the last ${duration(span)}`}
            onMouseMove={(e) => setHover(Math.min(width - right, Math.max(left, e.clientX - e.currentTarget.getBoundingClientRect().left)))}
            onMouseLeave={() => setHover(undefined)}>
            <rect width={width} height={height} fill='transparent' />
            {[0, yMax].map((n) => (
              <g key={n}>
                <line x1={left} x2={width - right} y1={y(n)} y2={y(n)} stroke={n ? 'var(--kda-line)' : 'var(--kda-axis)'} />
                <text x={left - 6} y={y(n) + 4} textAnchor='end'>
                  {n}
                </text>
              </g>
            ))}
            {showLimit && (
              <>
                <line x1={left} x2={width - right} y1={y(limit!)} y2={y(limit!)} stroke='var(--kda-ink2)' strokeWidth={1.5} strokeDasharray='6 4' />
                <text x={left + 4} y={y(limit!) + 13}>
                  max {limit}
                </text>
              </>
            )}
            <path d={`${line}V${bottom}H${x(data[0].t)}Z`} fill='var(--kda-blue)' fillOpacity={0.1} />
            <path d={line} fill='none' stroke='var(--kda-blue)' strokeWidth={2} strokeLinejoin='round' />
            <circle cx={x(now)} cy={y(last.n)} r={4} fill='var(--kda-blue)' stroke='var(--kda-card)' strokeWidth={2} />
            {hover !== undefined && <line x1={hover} x2={hover} y1={top} y2={bottom} stroke='var(--kda-ink2)' />}
            <text x={left} y={height - 3}>
              {duration(span)} ago
            </text>
            <text x={width - right} y={height - 3} textAnchor='end'>
              now
            </text>
          </svg>
          {hover !== undefined && under && (
            <div className='kda-tip' style={hover > width / 2 ? { right: width - hover + 8 } : { left: hover + 8 }}>
              {plural(under.n, 'pod')}, {duration(Math.max(0, now - at!))} ago
            </div>
          )}
        </>
      )}
    </div>
  );
};
