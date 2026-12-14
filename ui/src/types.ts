import * as React from 'react';

// What the extension reads of Argo CD's objects.
export interface Application {
  metadata: { name: string; namespace?: string };
  spec: {
    project?: string;
    destination?: { server?: string; name?: string; namespace?: string };
  };
}

export interface LiveResource {
  apiVersion?: string;
  kind?: string;
  metadata?: { name?: string; namespace?: string };
}

export interface ResourceRef {
  group: string;
  kind: string;
  namespace?: string;
  name: string;
}

// The backend's API, see backend/internal/scaling.
export type Status = 'failing' | 'fallback' | 'conflict' | 'maxed' | 'paused' | 'pending' | 'idle' | 'healthy' | 'none';

export interface Trigger {
  type: string;
  name?: string;
  metric?: string;
  current?: string;
  target?: string;
  unit?: string;
  wants?: number;
  deciding?: boolean;
  failing?: boolean;
  failures?: number;
  auth?: string;
  metadata?: Record<string, string>;
}

export interface Finding {
  code: string;
  severity: 'error' | 'warning' | 'info';
  title: string;
  detail?: string;
  fix?: string;
  snippet?: string;
}

export interface Condition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
}

export interface ScalerEvent {
  time?: string;
  type: string;
  reason: string;
  message: string;
  count?: number;
}

// n pods from t (unix seconds) on.
export interface Point {
  t: number;
  n: number;
}

export interface Scaler {
  ref: ResourceRef;
  managed: boolean;
  hpa?: string;
  target?: ResourceRef;
  status: Status;
  why: string;
  min: number;
  max: number;
  idle?: number;
  current?: number;
  ready?: number;
  desired?: number;
  fallbackReplicas?: number;
  formula?: string;
  pollingInterval?: number;
  cooldownPeriod?: number;
  lastActive?: string;
  lastScale?: string;
  triggers: Trigger[];
  conditions: Condition[];
  git: { state: 'free' | 'conflict' | 'ignored' | 'unknown' | 'unmanaged'; replicas?: number; selfHeal?: boolean };
  findings: Finding[];
  events: ScalerEvent[];
  history?: Point[];
}

export interface StatusResponse {
  application: string;
  cluster: string;
  keda: boolean;
  status: Status;
  scalers: Scaler[];
}

// Argo CD's extension API (window.extensionsAPI).
export interface ExtensionsAPI {
  registerResourceExtension(component: React.ComponentType<any>, group: string, kind: string, title: string, opts?: { icon: string }): void;
  registerStatusPanelExtension(component: React.ComponentType<any>, title: string, id: string, flyout?: React.ComponentType<any>): void;
  registerSystemLevelExtension?(component: React.ComponentType<any>, title: string, path: string, icon: string): void;
  registerAppViewExtension?(component: React.ComponentType<any>, title: string, icon: string): void;
}

declare global {
  interface Window {
    extensionsAPI?: ExtensionsAPI;
  }
}
