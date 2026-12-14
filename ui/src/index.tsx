import * as React from 'react';
import { useStatus, VIEW } from './api';
import { headline, Loading, Root, Scalers, StatusIcon } from './components';
import { GlobalScaling } from './dashboard';
import { Application, LiveResource, ResourceRef } from './types';

const TITLE = 'Autoscaling';
const ICON = 'fa-expand-arrows-alt';

// Status panel item: the most urgent autoscaler in a few words.
const StatusPanel = ({ application, openFlyout }: { application: Application; openFlyout: () => void }) => {
  const { data, error } = useStatus(application);
  const first = data?.scalers[0];
  return (
    <div className='application-status-panel__item' style={{ cursor: 'pointer' }} onClick={openFlyout}>
      <div style={{ lineHeight: '19.5px', marginBottom: '0.3em' }}>
        <label className='application-status-panel__item-name' style={{ marginBottom: 0 }}>
          AUTOSCALING
        </label>
      </div>
      <Root>
        {first && (
          <>
            <div style={{ fontSize: 15, fontWeight: 500, whiteSpace: 'nowrap' }} title={first.why}>
              <StatusIcon status={first.status} /> {headline(first)}
            </div>
            <div className='kda__2' style={{ marginTop: 4 }}>
              {first.target?.name || first.ref.name}, {first.current ?? '?'} of max {first.max}
              {data!.scalers.length > 1 && <div>and {data!.scalers.length - 1} more</div>}
            </div>
          </>
        )}
        {!first && (
          <span className='kda__2' title={error?.message}>
            {data ? 'None' : error ? 'Unavailable' : '…'}
          </span>
        )}
      </Root>
    </div>
  );
};

// Flyout of the status panel, and the application view (next to tree, list).
const AppScaling = ({ application }: { application: Application }) => {
  const state = useStatus(application);
  return (
    <Root style={{ padding: 16 }}>
      <Loading state={state}>{() => <Scalers data={state.data!} empty={`Nothing scales ${application.metadata.name}.`} />}</Loading>
    </Root>
  );
};

const ResourceTab = ({ application, resource }: { application: Application; resource: LiveResource }) => {
  const apiVersion = resource.apiVersion || '';
  const ref: ResourceRef = {
    group: apiVersion.includes('/') ? apiVersion.split('/')[0] : '',
    kind: resource.kind || '',
    namespace: resource.metadata?.namespace || '',
    name: resource.metadata?.name || '',
  };
  const state = useStatus(application, ref);
  return (
    <Root>
      <Loading state={state}>{() => <Scalers data={state.data!} empty={`Nothing scales this ${ref.kind}.`} />}</Loading>
    </Root>
  );
};

((window: Window) => {
  const api = window.extensionsAPI;
  if (!api) return;
  const kinds: Array<[string, string]> = [
    ['keda.sh', 'ScaledObject'],
    ['keda.sh', 'ScaledJob'],
    ['autoscaling', 'HorizontalPodAutoscaler'],
    ['apps', 'Deployment'],
    ['apps', 'StatefulSet'],
    ['argoproj.io', 'Rollout'],
  ];
  kinds.forEach(([group, kind]) => api.registerResourceExtension(ResourceTab, group, kind, TITLE, { icon: 'fa ' + ICON }));
  api.registerStatusPanelExtension(StatusPanel, TITLE, 'keda', AppScaling);
  if (api.registerSystemLevelExtension) {
    api.registerSystemLevelExtension(GlobalScaling, TITLE, '/autoscaling', ICON);
  }
  if (api.registerAppViewExtension) {
    api.registerAppViewExtension(AppScaling, VIEW, ICON);
  }
})(window);
