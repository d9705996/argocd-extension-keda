import * as React from 'react';

export interface Filters {
  cluster: string;
  project: string;
  app: string; // application name
  namespace: string;
  level: string;
  cause: string; // finding code
  q: string;
}

const KEYS: Array<keyof Filters> = ['cluster', 'project', 'app', 'namespace', 'level', 'cause', 'q'];
export const noFilters: Filters = { cluster: '', project: '', app: '', namespace: '', level: '', cause: '', q: '' };
export const isFiltered = (f: Filters) => KEYS.some((k) => f[k]);

// Filters live in the URL (kda-* params) so a filtered view can be shared.
const PREFIX = 'kda-';

export function useFilters(): [Filters, (change: Partial<Filters>) => void] {
  const [f, setF] = React.useState<Filters>(() => {
    const p = new URLSearchParams(window.location.search);
    const out = { ...noFilters };
    KEYS.forEach((k) => (out[k] = p.get(PREFIX + k) || ''));
    return out;
  });
  const change = (c: Partial<Filters>) => {
    const n = { ...f, ...c };
    setF(n);
    const url = new URL(window.location.href);
    KEYS.forEach((k) => (n[k] ? url.searchParams.set(PREFIX + k, n[k]) : url.searchParams.delete(PREFIX + k)));
    window.history.replaceState(window.history.state, '', url.toString());
  };
  return [f, change];
}

export const textMatches = (q: string, ...fields: Array<string | undefined>) => {
  const t = q.trim().toLowerCase();
  return !t || fields.some((s) => s && s.toLowerCase().includes(t));
};

export const Select = ({ label, value, options, names, onChange }: { label: string; value: string; options: string[]; names?: Record<string, string>; onChange: (v: string) => void }) => (
    <select className={'kda-select' + (value ? ' kda-select--set' : '')} aria-label={label} value={value} onChange={(e) => onChange(e.target.value)}>
      <option value=''>All {label}</option>
      {(value && !options.includes(value) ? [value, ...options] : options).map((v) => (
        <option key={v} value={v}>
          {names?.[v] || v}
        </option>
      ))}
    </select>
);
