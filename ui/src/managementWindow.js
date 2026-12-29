const operationListeners = new WeakMap();
export function subscribeManagementOperations(api, listener, origin) {
  let listeners = operationListeners.get(api);
  if (!listeners) operationListeners.set(api, listeners = new Set());
  const entry = {listener, origin};
  listeners.add(entry);
  return () => { listeners.delete(entry); if (!listeners.size) operationListeners.delete(api); };
}
function notifyManagementOperation(api, operation, origin) {
  for (const entry of operationListeners.get(api) || []) {
    if (origin && entry.origin === origin) continue;
    entry.listener(operation);
  }
}

const authorizationTools = new Set(['authz.sdk.namedPolicies.manage','authz.sdk.policies.get','authz.sdk.policies.context','authz.sdk.policies.create','authz.sdk.policies.replace','authz.sdk.authorization.check']);
export const isManagedMCPTool = method => typeof method === 'string' && (method.startsWith('studio.sdk.') || authorizationTools.has(method));

export {resourceWindowMetadata as managementWindowMetadata} from 'forge/resource-window/metadata';

export function managementWindowTransport(api, metadata, onOperationCompleted, origin) {
  return async ({dataSourceRef, options = {}}) => {
    const source = metadata.dataSource[dataSourceRef];
    if (!source) throw new Error('Unknown management datasource.');
    if (source.backend?.kind === 'inline') return {data: source.backend.rows || []};
    const method = source.backend?.method;
    if (source.backend?.kind === 'mcp_protocol') {
      // Catalog discovery stays on the host-selected namespace runtime; window
      // metadata cannot supply a URL, credentials, or an arbitrary RPC method.
      if (source.backend.service !== 'runtime' || source.backend.method !== 'tools/list') throw new Error('Unsupported management MCP catalog.');
      if (typeof api.invokeManagementProtocol === 'function') return api.invokeManagementProtocol('runtime', 'tools/list', {signal: options.signal});
      return {tools: await api.listMCPTools()};
    }

    if (source.backend?.kind !== 'mcp_tool' || typeof method !== 'string' || !method) throw new Error('Unsupported management datasource operation.');
    // Keep every release operation on the existing, authenticated namespace
    // transport. A metadata document cannot inject a host or select a caller.
    if (typeof api.callReleaseTool === 'function' && ['releases/list','releases/candidates','releases/publish'].includes(method)) {
      const input=options.inputParameters||{};
      const {namespace,componentId}=input;
      if (!namespace) throw new Error('Select a namespace to inspect releases.');
      if(method==='releases/list'){
        if(dataSourceRef==='workbench_revision_destinations')return api.callReleaseTool(method,{namespace,...(input.name ? {name:input.name} : {})});
        if (typeof componentId !== 'string' || !componentId.trim()) throw new Error('Select a component to inspect releases.');
        return api.callReleaseTool(method, {namespace,componentId});
      }
      if(method==='releases/candidates') {
        const {uri,version}=input;
        if(!uri||!Number.isSafeInteger(version)||version<1)throw new Error('Choose an exact revision.');
        return api.callReleaseTool(method,{namespace,uri,version});
      }
      const {name,description,roots,policies,expectedRevision,scope,inactive}=input;
      const result=await api.callReleaseTool(method,{namespace,name,description,roots,policies,expectedRevision,...(input.public===true?{public:true}:{}),...(scope?{scope}:{}),...(inactive===true?{inactive}:{} )});
      notifyManagementOperation(api,method,origin);
      await onOperationCompleted?.(method,result);
      return result;
    }
    if (typeof api.invokeManagementTool === 'function') {
      const result = await api.invokeManagementTool(method, options.inputParameters || {}, {signal: options.signal});
      notifyManagementOperation(api, method.replace(/^studio\.sdk\./, ''), origin);
      await onOperationCompleted?.(method);
      return result;
    }
    if (!isManagedMCPTool(method)) throw new Error('This host has no adapter for the management tool.');
    // Only the host-selected Studio SDK receives requests; a window cannot
    // replace its endpoint or the signed-in identity.
    const operation = method.startsWith('studio.sdk.') ? method.slice('studio.sdk.'.length) : method;
    const result = typeof api.fetchMCPDataSource === 'function'
      ? await api.fetchMCPDataSource({...source, selectors:undefined}, options.inputParameters || {})
      : await (api.nativeCallTool ? api.nativeRequest(null, operation, options.inputParameters || {}) : api.invoke(operation, options.inputParameters || {}));
    notifyManagementOperation(api, operation, origin);
    await onOperationCompleted?.(operation,result);
    return result;
  };
}
