import React, {useMemo} from 'react';
import ReleaseManager from 'forge/release-manager';
import {createReleaseMCPAdapter} from 'forge/release-manager/adapter';

export default function ReleaseWorkspace({api, namespace, scope, initialChannel, onEditInNamespace}) {
  const adapter = useMemo(() => createReleaseMCPAdapter({
    namespace, scope,
    callTool: (method,input) => {
      if (scope && input.scope !== scope) throw new Error('The release interface does not support this scope.');
      return api.callReleaseTool(method,input);
    },
    listPolicies: () => api.listReleasePolicies(),
    createNamedPolicy: api.createNamedPolicy?.bind(api),
  }),[api,namespace,scope]);
  return <ReleaseManager api={adapter} channelKey={{namespace,scope}} initialChannel={initialChannel} onEditInNamespace={onEditInNamespace}/>;
}
