import * as React from 'react';
import { Status } from './types';

// Four levels carry the color; the eight states only differ in icon and words.
export type Level = 'critical' | 'warning' | 'quiet' | 'good';

export const LEVELS: Record<Level, { label: string; color: string; icon: string }> = {
  critical: { label: 'Broken', color: 'var(--kda-critical)', icon: 'fa-times-circle' },
  warning: { label: 'Needs attention', color: 'var(--kda-warning)', icon: 'fa-exclamation-triangle' },
  good: { label: 'Working', color: 'var(--kda-good)', icon: 'fa-check-circle' },
  quiet: { label: 'Asleep', color: 'var(--kda-quiet)', icon: 'fa-moon' },
};
export const LEVEL_ORDER = Object.keys(LEVELS) as Level[];

export const STATUS: Record<Status, { label: string; level: Level; icon: string }> = {
  failing: { label: 'Failing', level: 'critical', icon: 'fa-times-circle' },
  fallback: { label: 'Fallback', level: 'critical', icon: 'fa-life-ring' },
  conflict: { label: 'Conflict', level: 'warning', icon: 'fa-code-branch' },
  maxed: { label: 'At maximum', level: 'warning', icon: 'fa-arrow-alt-circle-up' },
  paused: { label: 'Paused', level: 'warning', icon: 'fa-pause-circle' },
  pending: { label: 'Starting', level: 'quiet', icon: 'fa-hourglass-half' },
  idle: { label: 'Asleep', level: 'quiet', icon: 'fa-moon' },
  healthy: { label: 'Working', level: 'good', icon: 'fa-check-circle' },
  none: { label: 'None', level: 'quiet', icon: 'fa-minus-circle' },
};

export const colorOf = (s: Status) => LEVELS[STATUS[s].level].color;

const CSS = `
.kda { --kda-ink: #191919; --kda-ink2: #5c6670; --kda-card: #ffffff; --kda-line: #e4e8eb; --kda-axis: #c2c8cd; --kda-wash: #f3f6f8;
  --kda-blue: #257de0; --kda-critical: #dc3c3d; --kda-warning: #fbb315; --kda-good: #0aac23; --kda-quiet: #9aa7b1; --kda-link: #1b64be;
  font-size: 13px; color: var(--kda-ink); }
.theme-dark .kda { --kda-ink: #efefef; --kda-ink2: #9c9c9c; --kda-card: #191919; --kda-line: #303030; --kda-axis: #474747; --kda-wash: #232323;
  --kda-blue: #338ced; --kda-quiet: #6f7a83; --kda-link: #6aabf1; }
.kda * { box-sizing: border-box; }
.kda a { color: var(--kda-link); }
.kda button { font: inherit; color: inherit; }
.kda__2 { color: var(--kda-ink2); }
.kda__mono { font-family: 'Roboto Mono', Menlo, Consolas, monospace; font-size: 12px; }
.kda-page { padding: 18px 24px 40px; }
.kda-grid { display: grid; gap: 12px; }

.kda-top { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
.kda-top h3 { font-size: 20px; font-weight: 500; margin: 0 auto 0 0; }
.kda-input, .kda-select { height: 32px; border: 1px solid var(--kda-axis); border-radius: 6px; padding: 0 10px; font: inherit; background: var(--kda-card); color: inherit; }
.kda-select { flex: 1 1 130px; min-width: 0; max-width: 220px; }
.kda-select option { background: var(--kda-card); }
.kda-select--set { border-color: var(--kda-blue); box-shadow: 0 0 0 1px var(--kda-blue) inset; }
.kda-filters { display: flex; gap: 8px; flex-wrap: wrap; margin-bottom: 14px; }
.kda-input { flex: 1 1 160px; min-width: 0; }
.kda-btn { height: 32px; border: 1px solid var(--kda-axis); border-radius: 6px; padding: 0 12px; background: var(--kda-card); cursor: pointer; white-space: nowrap; }
.kda-btn:hover { border-color: var(--kda-blue); }
.kda button:focus-visible, .kda a:focus-visible { outline: 2px solid var(--kda-blue); outline-offset: 2px; }

.kda-panel { background: var(--kda-card); border: 1px solid var(--kda-line); border-radius: 8px; padding: 14px 16px; min-width: 0; }
.kda-panel__t { font-size: 13px; font-weight: 500; color: var(--kda-ink2); margin: 0 0 10px; }
.kda-summary { grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); margin-bottom: 22px; }
.kda-hero { font-size: 48px; font-weight: 500; line-height: 1; }
.kda-hero small { font-size: 15px; font-weight: 400; color: var(--kda-ink2); margin-left: 8px; }
.kda-h { font-size: 15px; font-weight: 500; margin: 0 0 10px; }
.kda-h span { color: var(--kda-ink2); font-weight: 400; margin-left: 4px; }

.kda-seg { display: flex; gap: 2px; height: 28px; margin: 16px 0 10px; }
.kda-seg button { border: none; border-radius: 4px; padding: 0 8px; min-width: 6px; cursor: pointer; text-align: left; font-weight: 500; transition: opacity .15s; }
.kda-legend { display: flex; flex-wrap: wrap; gap: 2px 4px; margin-left: -8px; }
.kda-legend button { border: none; background: none; border-radius: 4px; padding: 3px 8px; cursor: pointer; }
.kda-legend button:hover, .kda-legend button[aria-pressed=true] { background: var(--kda-wash); }
.kda-legend button[aria-pressed=true] { font-weight: 500; }

.kda-causes button { display: grid; grid-template-columns: 150px 1fr; align-items: center; gap: 10px; width: 100%; border: none; background: none; border-radius: 4px; padding: 5px 8px; margin: 0 -8px; cursor: pointer; text-align: left; }
.kda-causes button:hover, .kda-causes button[aria-pressed=true] { background: var(--kda-wash); }
.kda-bar { display: flex; align-items: center; gap: 8px; }
.kda-bar > i { height: 14px; border-radius: 0 4px 4px 0; background: var(--kda-blue); flex: none; min-width: 3px; }

.kda-cards { grid-template-columns: repeat(auto-fill, minmax(290px, 1fr)); margin-bottom: 24px; }
.kda-card { display: flex; gap: 14px; align-items: center; color: inherit !important; text-decoration: none; transition: border-color .15s, transform .15s; }
.kda-card:hover { border-color: var(--kda-blue); transform: translateY(-1px); }
.kda-card__h { font-size: 15px; font-weight: 500; line-height: 1.3; margin-bottom: 5px; }
.kda-card__n { color: var(--kda-ink2); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

.kda-rows { grid-template-columns: repeat(auto-fill, minmax(380px, 1fr)); gap: 0 28px; padding: 6px 16px; margin-bottom: 18px; }
.kda-row { display: grid; grid-template-columns: 18px minmax(0, 1fr) 110px 64px; gap: 10px; align-items: center; padding: 9px 0; color: inherit !important; text-decoration: none; border-bottom: 1px solid var(--kda-line); margin-bottom: -1px; }
.kda-row:hover b { color: var(--kda-link); }
.kda-row > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.kda-row b { font-weight: 500; }
.kda-meter { position: relative; height: 8px; border-radius: 4px; overflow: hidden; }
.kda-meter i { position: absolute; inset: 0; }
.kda-num { text-align: right; font-variant-numeric: tabular-nums; }

.kda-scaler { margin-bottom: 14px; padding: 18px 20px; }
.kda-scaler__head { display: flex; align-items: baseline; gap: 10px; flex-wrap: wrap; margin-bottom: 14px; }
.kda-scaler__head h3 { font-size: 20px; font-weight: 500; margin: 0; }
.kda-scaler__body { display: grid; grid-template-columns: 170px repeat(auto-fit, minmax(260px, 1fr)); gap: 16px 30px; align-items: start; }
.kda-asks { display: grid; grid-template-columns: fit-content(150px) 1fr; gap: 0 12px; align-items: center; }
.kda-asks__l { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 7px 0; }
.kda-asks__p { position: relative; align-self: stretch; display: flex; align-items: center; }
.kda-limit { position: absolute; top: 0; bottom: 0; border-left: 1.5px dashed var(--kda-ink2); }

.kda-chart { position: relative; }
.kda-chart svg { display: block; overflow: visible; }
.kda-chart text { font-size: 11px; fill: var(--kda-ink2); }
.kda-tip { position: absolute; top: 0; pointer-events: none; background: var(--kda-ink); color: var(--kda-card); border-radius: 4px; padding: 3px 8px; font-size: 12px; white-space: nowrap; z-index: 2; }

.kda-problem { border-top: 1px solid var(--kda-line); padding: 11px 0; margin-top: 14px; }
.kda-problem + .kda-problem { margin-top: 0; }
.kda-problem__t { display: flex; align-items: center; gap: 8px; width: 100%; border: none; background: none; padding: 0; text-align: left; cursor: pointer; font-weight: 500 !important; }
.kda-problem__t em { margin-left: auto; font-style: normal; font-weight: 400; color: var(--kda-link); white-space: nowrap; }
.kda-problem p { margin: 8px 0 0 22px; max-width: 80ch; line-height: 1.5; overflow-wrap: anywhere; }
.kda-pre { position: relative; margin: 10px 0 0 22px; padding: 10px 12px; background: var(--kda-wash); border-radius: 6px; font-family: 'Roboto Mono', Menlo, Consolas, monospace; font-size: 12px; white-space: pre; overflow-x: auto; }
.kda-pre .kda-btn { position: absolute; top: 8px; right: 8px; height: 26px; }
.kda-more { border: none; background: none; padding: 10px 0 0; color: var(--kda-link) !important; cursor: pointer; }
.kda-details { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 18px 30px; margin-top: 14px; padding-top: 14px; border-top: 1px solid var(--kda-line); }
.kda-details h4 { font-size: 13px; font-weight: 500; margin: 0 0 6px; }
.kda-kv { display: grid; grid-template-columns: fit-content(150px) 1fr; gap: 3px 14px; margin: 0 0 8px; overflow-wrap: anywhere; }
.kda-kv > :nth-child(odd) { color: var(--kda-ink2); }
.kda-empty { padding: 26px; text-align: center; color: var(--kda-ink2); }
.kda-error { padding: 10px 0; }
@media (max-width: 900px) { .kda-scaler__body { grid-template-columns: 1fr; } }
@media (prefers-reduced-motion: reduce) { .kda * { transition: none !important; } }
`;

export const Styles = () => <style>{CSS}</style>;
