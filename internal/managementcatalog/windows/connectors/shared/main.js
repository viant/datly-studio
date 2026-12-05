(() => {
 const rules = connectorBehavior();
 const ds = id => context.Context(id).handlers.dataSource;
 const draft = () => ds('connector_draft');
 const call = (operation, parameters) => ds('connector_' + operation).fetchRecords({parameters});
 const selected = () => ds('connectors').peekSelection()?.selected;
 const record = result => {const value=result?.rows??result?.data??result;return Array.isArray(value)?value[0]:value;};
 let busy = false;
 const run = async fn => {
  if (busy) return false;
  busy = true;
  ds('connector_state').setFormField({item:{dataField:'pending'},value:true});
  try { await fn(); return true; }
  catch (error) { draft().setFormField({item:{dataField:'outcome'},value:error.message}); return false; }
  finally { busy = false; ds('connector_state').setFormField({item:{dataField:'pending'},value:false}); }
 };
 const refresh = () => ds('connectors').fetchCollection();
 const open = values => {
  draft().setFormData({values});
  context.handlers.window.openDialog({execution:{args:['connector-editor']}});
 };
 const scopeLabel = row => row.namespaceName || row.scopeId || 'Global';
 const reload = async row => ({
  ...record(await call('get',rules.identity(row))),
  ...rules.identity(row),
  namespaceName: row.namespaceName,
  scopeLabel: scopeLabel(row)
 });
 const showSaved = (current, outcome) => draft().setFormData({values:{...current,originalSecretRefDisplay:current.secretRefDisplay||'',originalDSNDisplay:current.dsnDisplay||'',editing:true,dsnTemplate:current.dsnDisplay||'',secretURL:'',secretKey:'',clearSecret:false,...rules.discoveryDraft(current.options),discoveryConfigured:Boolean(current.options?.discovery),outcome}});
 const probeOutcome = result => [result.status==='passed'?'Connection passed.':`Connection failed${result.errorCode?` [${result.errorCode}]`:''}.`,result.message,result.testedAt?`Tested at ${result.testedAt}`:''].filter(Boolean).join('\n');
 return {
  initialize: () => ds('connectors').setInputParameters({includeScoped:true}),
  refreshConnectors:()=>run(refresh),
  connectorScope: props => scopeLabel(props.row),
  connectorStatus: props => props?.row?.status,
  connectorState: props => {const active=props?.row?.status==='active';return {text:active?'On':'Off',intent:active?'success':'danger',minimal:false,title:active?'On — click to disable':'Off — click to activate'};},
  toggleConnector: props => run(async () => {
   const row=props?.row||selected();if(!row)throw new Error('Select a connector.');
   await call(row.status==='active'?'disable':'activate',{...rules.identity(row),etag:row.etag});await refresh();
  }),
  newConnector: () => run(async () => {
   const choices = [{scopeId:'', label:'Global'}];
   let outcome = '';
   try {
    const pageSize = 500;
    for (let offset = 0; ; offset += pageSize) {
     const result = await ds('connector_namespaces').fetchRecords({parameters:{status:'active',limit:pageSize,offset}});
     const page = record(result).items;
     for (const row of page) {
      if (row.canCreateConnector) choices.push({scopeId:row.namespaceId, label:row.name, owner:row.ownerId});
     }
     if (page.length < pageSize) break;
    }
   } catch (error) {
    choices.length = 1;
    outcome = 'Could not load namespace choices. ' + error.message;
   }
   ds('connector_scopes').setCollection(choices.map(row=>({...row,id:row.scopeId || 'global',display:row.owner ? row.label+' ('+row.owner+')' : row.label})));
   open({name:'',scopeId:'',scopeLabel:'Global',driver:'mysql',dsnTemplate:'',secretURL:'',secretKey:'',description:'',options:'{}',catalogRows:[],schemaRows:[],editing:false,outcome});
  }),
  editConnector: props => run(async () => {
   const row = props?.row||selected(); if (!row) throw new Error('Select a connector.');
   const current = await reload(row);
   open({...current,originalSecretRefDisplay:current.secretRefDisplay||'',originalDSNDisplay:current.dsnDisplay||'',editing:true,dsnTemplate:current.dsnDisplay||'',secretURL:'',secretKey:'',clearSecret:false,...rules.discoveryDraft(current.options),discoveryConfigured:Boolean(current.options?.discovery),outcome:'Edit the DSN or secret reference directly. Unchanged values keep the saved configuration.'});
  }),
  applyYAML: () => run(async () => {
   const form=draft().getFormData(), value=utilities.yaml.parse(form.yamlText||'');
   const patch={...form,...rules.yamlPatch(value)};
   draft().setFormData({values:patch});
  }),
  saveConnector: () => run(async () => {
   const form=draft().getFormData();
   const {operation,parameters}=rules.saveRequest(form);
   await call(operation,parameters);
   refresh();
  }),
  saveAndTestConnector: () => run(async () => {
   const form=draft().getFormData();
   const {operation,parameters}=rules.saveRequest(form);
   await call(operation,parameters);
   const choice=ds('connector_scopes').getCollection().find(row=>row.scopeId===parameters.scopeId);
   const target={...rules.identity(parameters), namespaceName:form.namespaceName || choice?.label};
   showSaved(await reload(target),'Configuration saved. Testing connection (30-second timeout)…');
   await refresh();
   const result=record(await call('test',rules.identity(target)));
   showSaved(await reload(target),probeOutcome(result));
   await refresh();
  }),
  testConnector: props => run(async () => {
   const row=props?.row||selected();if(!row)throw new Error('Select a connector.');
   draft().setFormField({item:{dataField:'outcome'},value:'Testing connection…'});
   const result=record(await call('test',rules.identity(row)));
   draft().setFormField({item:{dataField:'outcome'},value:probeOutcome(result)});await refresh();
  }),
  reloadConnector: () => run(async () => {const form=draft().getFormData();showSaved(await reload(form),'Reloaded current revision.');}),
  searchConnectors: () => run(async () => {
   const filter=ds('connector_filter').getFormData();
   ds('connectors').setInputParameters({includeScoped:true,query:(filter.query||'').trim(),status:filter.status||'',offset:0});
   await refresh();
  }),
  confirmDeleteConnector: props => run(async () => {
   const row=props?.row||selected();if(!row)throw new Error('Select a connector.');
   if(row.status==='active')throw new Error('Disable the connector before deleting it.');
   const outcome = row.scopeId
    ? 'After removal, this namespace can inherit a global connector of the same name if one exists. Each component using it as its default must have access to an eligible global connector.'
    : 'Deletion is blocked while a component references this connector.';
   draft().setFormData({values:{...rules.identity(row),scopeLabel:scopeLabel(row),etag:row.etag,outcome}});
   context.handlers.window.openDialog({execution:{args:['connector-delete']}});
  }),
  deleteConnector: () => run(async () => {
   const form=draft().getFormData();await call('delete',{...rules.identity(form),etag:form.etag});await refresh();
  }),
 };
})()
