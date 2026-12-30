(() => {
 const ds=id=>context.Context(id).handlers.dataSource;
 const draft=()=>ds('namespace_draft');
 const call=(operation,parameters)=>ds('namespace_'+operation).fetchRecords({parameters});
 const record=result=>{const value=result?.rows??result?.data??result;return Array.isArray(value)?value[0]:value;};
 let busy=false;
 const run=async fn=>{if(busy)return false;busy=true;draft().setFormField({item:{dataField:"pending"},value:true});try{await fn();return true;}catch(error){draft().setFormField({item:{dataField:'outcome'},value:error.message});return false;}finally{busy=false;draft().setFormField({item:{dataField:"pending"},value:false});}};
 const refresh=()=>ds('namespaces').fetchCollection();
 const open=values=>{draft().setFormData({values});context.handlers.window.openDialog({context:context.Context('namespace_draft'),execution:{args:['namespace-editor']}});};
 const roleRows=values=>(values||[]).map(role=>({role}));
 const roleValues=(rows,label)=>{
  if(!Array.isArray(rows)||rows.some(row=>typeof row?.role!=='string'||!row.role.trim()))throw new Error(`Enter each ${label} role or remove its empty row.`);
  return [...new Set(rows.map(row=>row.role.trim()))];
 };
 const edit=current=>open({...current,reportStatus:'Choose Reporting to load reader settings.',editReports:false,saveVisible:current.canManage!==false,editing:true,viewerRoleRows:roleRows(current.allowedRoles),managerRoleRows:roleRows(current.managerRoles),auditViewerRoleRows:roleRows(current.auditViewerRoles),mcpPort:current.mcpPort??0,outcome:''});
 const defaultHandler='github.com/viant/datly-studio/runtime/reporting.DefaultHandler';
 const toolNames=form=>[form.reportList||'list_reports',form.reportDescribe||'describe_report',form.reportRun||'run_report'].map(name=>form.reportPrefix&&!name.startsWith(form.reportPrefix)?form.reportPrefix+name:name);
 const set=(dataField,value)=>draft().setFormField({item:{dataField},value});
 const policyForm=()=>{
  const form=draft().getFormData();
  if(!form.canEdit||!form.namespaceId)throw new Error('Select a namespace you can manage.');
  return form;
 };
 const exceptionLabel=row=>row.componentId+' · v'+row.versionNo+' · source '+row.sourceRevision;
 const showExceptions=entries=>{
  const rows=entries.map(entry=>({id:exceptionLabel(entry),label:exceptionLabel(entry)}));
  ds('namespace_approved').setCollection(rows);
  set('predicateExceptions',entries);
  set('approvedReader',rows[0]?.id||'');
  set('hasExceptions',rows.length>0);
 };
 const currentHandler=()=>{const form=draft().getFormData();return form.handlers?.find(row=>row.name===form.selectedHandler);};
 const handlerPins=()=>{
  const form=draft().getFormData(),row=currentHandler();
  const version=row?.revisions?.find(r=>r.revision===Number(form.selectedRevision));
  set('handlerContract',version?[version.package,...(version.readers?.length?version.readers.map(r=>r.componentId+' · v'+r.version+' · source '+r.sourceRevision):['No required readers'])].join('\n'):'');
  set('canActivate',!!version&&version.revision!==row?.servingRevision);
  set('canRollback',!!version&&version.revision!==row?.activeRevision&&row?.channelRevision>1);
 };
 const selectHandler=()=>{
  const row=currentHandler(),revisions=row?.revisions||[];
  ds('namespace_handler_versions').setCollection(revisions.map(r=>({id:String(r.revision),label:'v'+r.revision+(r.revision===row.activeRevision?' · active':'')})));
  set('selectedRevision',row?String(row.availableRevision):'');
  set('handlerState',row?('Available v'+row.availableRevision+' · '+(row.activeRevision?'Active v'+row.activeRevision:'Inactive')+(row.servingRevision!==row.activeRevision?' · This host '+(row.servingRevision?'serves v'+row.servingRevision:'is not serving'):'')+' · '+row.verification):'No custom handlers registered for this namespace.');
  set('canDeactivate',!!row?.activeRevision);
  handlerPins();
 };
 const showHandlers=(items,selected)=>{
  if(!Array.isArray(items))throw new Error('Handler list unavailable.');
  ds('namespace_handler_options').setCollection(items.map(row=>({id:row.name,label:row.name+' · '+(row.activeRevision?'v'+row.activeRevision:'inactive')})));
  set('handlers',items);set('hasHandlers',items.length>0);
  set('selectedHandler',items.find(row=>row.name===selected)?.name||items[0]?.name||'');
  selectHandler();
 };
 const loadHandlers=async name=>record(await call('handlers_list',{name})).items;
 const changeHandler=action=>run(async()=>{
  const form=draft().getFormData(),row=currentHandler();
  if(!row)throw new Error('Select a handler.');
  const request={name:form.name,handler:row.name,expectedRevision:row.channelRevision};
  if(action!=='deactivate')request.revision=Number(form.selectedRevision);
  try{
   const response=record(await call('handlers_'+action,request));
   showHandlers(response.items,row.name);
   set('outcome',row.name+(action==='deactivate'?' deactivated. Other tools remain available.':' activated at v'+request.revision+'. Verify the signed MCP call before switching clients.'));
  }catch(error){
   try{showHandlers(await loadHandlers(form.name),row.name);}catch{ /* Keep the original error if readback is unavailable. */ }
   throw error;
  }
 });
 const reportPreview=()=>{const form=draft().getFormData();set('reportNames',toolNames(form).join(' · '));};
 return {
  reportPreview,
  openHandlers:()=>run(async()=>{
   const row=ds('namespaces').peekSelection()?.selected;
   if(!row||row.canManage===false)throw new Error('Select a namespace you can manage.');
   const items=await loadHandlers(row.name);
   draft().setFormData({values:{name:row.name,outcome:''}});
   showHandlers(items);
   context.handlers.window.openDialog({context:context.Context('namespace_draft'),execution:{args:['namespace-handlers']}});
  }),
  selectHandler,handlerPins,
  refreshHandlers:()=>run(async()=>{const form=draft().getFormData();showHandlers(await loadHandlers(form.name),form.selectedHandler);set('outcome','');}),
  activateHandler:()=>changeHandler('activate'),
  deactivateHandler:()=>changeHandler('deactivate'),
  rollbackHandler:()=>changeHandler('rollback'),
  namespaceTab:props=>{
   const active=props.tabId==='namespace-reporting';
   set('reportTab',active);
   set('saveVisible',active?draft().getFormData()?.editReports===true:draft().getFormData()?.canManage!==false);
   const form=draft().getFormData();
   if(!active||form.reportLoaded)return;
   if(!form.editing){set('reportStatus','Save the namespace first to configure reporting.');return;}
   return run(async()=>{
    const result=record(await call('settings_get',{name:form.name}));
    if(result?.etag!==form.etag)throw new Error('Namespace settings changed. Reload the saved revision.');
    const report=result.settings?.reporting||{},tools=report.tools||{};
    const values={...draft().getFormData(),reportLoaded:true,editReports:result.canEdit===true&&!result.reportingManaged,
     reportStatus:result.reportingManaged?'Managed by deployment. This namespace uses a locked reporting handler.':"Only local internal readers marked with #setting($_ = $const('StudioReportID','my_report')) are eligible. Public tools stay separate. Writers and custom components are excluded.",
     reportEnabled:!!report.enabled,reportPrefix:report.toolPrefix||'',reportHandler:report.handler||defaultHandler,
     reportList:tools.list||'list_reports',reportDescribe:tools.describe||'describe_report',reportRun:tools.run||'run_report'};
    values.saveVisible=values.reportTab?values.editReports:values.canManage!==false;
    values.reportNames=toolNames(values).join(' · ');
    draft().setFormData({values});
   });
  },
  namespaceTitle:({row})=>({text:row.title||row.name}),
  selectCurrentNamespace:({collection})=>{
   const current=context.windowState?.parameters?.currentNamespace;
   if(!current)return;
   const matches=current.namespaceId
    ?collection.filter(row=>row.namespaceId===current.namespaceId)
    :current.name?collection.filter(row=>row.name===current.name):[];
   const selected=matches.length===1?matches[0]:null;
   ds('namespaces').setSelected({selected,rowIndex:selected?collection.indexOf(selected):-1});
  },
  selectNamespace:async props=>{
   const source=ds('namespaces'),row=props.row;
   if(!row)return false;
   const result=await context.services.hostWindow.complete(row);
   if(result===false)return false;
   source.setSelected({selected:row,rowIndex:props.rowIndex});
   return true;
  },
  initialize:()=>run(async()=>{const permissions=record(await ds("namespace_permissions").fetchRecords({parameters:{limit:1}}));draft().setFormField({item:{dataField:"canCreate"},value:permissions?.canCreate===true});}),
  newNamespace:()=>{if(draft().getFormData()?.canCreate!==true)return false;return open({name:'',title:'',description:'',visibility:'private',viewerRoleRows:[],managerRoleRows:[],auditViewerRoleRows:[],mcpEnabled:false,mcpPort:0,editing:false,status:'active',outcome:''});},
  editNamespace:()=>run(async()=>{const row=ds('namespaces').peekSelection()?.selected;if(!row)throw new Error('Select a namespace.');edit(record(await call('get',{name:row.name})));}),
  editNamespacePolicies:()=>run(async()=>{
   const row=ds('namespaces').peekSelection()?.selected;if(!row)throw new Error('Select a namespace.');if(row.canManage===false)throw new Error('This namespace is read-only.');
   const result=record(await call('settings_get',{name:row.name})),security=result.settings?.security,limits=result.settings?.resourceLimits||{};
   draft().setFormData({values:{...row,etag:result.etag,canEdit:result.canEdit===true,predicatePackageRows:(security?.predicatePackages||[]).map(packagePath=>({packagePath})),requireSecurityPredicate:security?.requireSecurityPredicate===true,requireInternalComponents:security?.requireInternalComponents===true,maxBytesProcessed:limits.maxBytesProcessed??'',maxReferencedTables:limits.maxReferencedTables??'',maxReturnedRows:limits.maxReturnedRows??'',outcome:''}});
   ds('namespace_reader_options').setCollection([]);
   showExceptions(security?.predicateExceptions||[]);
   context.handlers.window.openDialog({context:context.Context('namespace_draft'),execution:{args:['namespace-policies']}});
  }),
  findPolicyReaders:()=>run(async()=>{
   const form=policyForm();
   set('hasReaderOptions',false);set('readerId','');set('readerVersion','');set('reviewedReader',null);set('readerSummary','');
   ds('namespace_reader_options').setCollection([]);
   const page=record(await call('reader_search',{namespaceId:form.namespaceId,namespace:form.name,status:'active',query:(form.readerSearch||'').trim(),limit:25}));
   const readers=(page.items||[]).filter(r=>r.namespace===form.name).map(r=>({id:r.id,label:r.title+' ('+r.slug+')'}));
   ds('namespace_reader_options').setCollection(readers);
   set('hasReaderOptions',readers.length>0);set('readerId',readers[0]?.id||'');
   set('outcome',readers.length===25?'Showing 25 readers. Narrow the search to see other matches.':readers.length?'':'No readers found.');
  }),
  clearReaderReview:()=>{set('reviewedReader',null);set('readerSummary','');},
  reviewPolicyReader:()=>run(async()=>{
   const form=policyForm(),reportId=form.readerId;
   if(!reportId)throw new Error('Find and select a reader first.');
   set('reviewedReader',null);set('readerSummary','');
   const versionNo=Number(form.readerVersion);
   if(form.readerVersion && (!Number.isSafeInteger(versionNo)||versionNo<1))throw new Error('Enter a positive version number or leave it blank for the latest version.');
   const scope={namespaceId:form.namespaceId,reportId};
   const v=versionNo?record(await call('reader_get',{...scope,versionNo})):record(await call('reader_latest',{...scope,input:{limit:1,offset:0}})).items?.[0];
   if(!v||v.reportId!==reportId||!Number.isSafeInteger(v.sourceRevision)||v.sourceRevision<1||!Number.isSafeInteger(v.versionNo)||v.versionNo<1||(versionNo&&v.versionNo!==versionNo))throw new Error('Reader revision unavailable.');
   const current=policyForm();
   if(current.namespaceId!==form.namespaceId||current.readerId!==reportId||current.readerVersion!==form.readerVersion)return;
   const entry={componentId:reportId,versionNo:v.versionNo,sourceRevision:v.sourceRevision};
   if(form.predicateExceptions.some(row=>exceptionLabel(row)===exceptionLabel(entry)))throw new Error('This revision is already approved.');
   set('reviewedReader',entry);set('readerSummary',exceptionLabel(entry));set('outcome','');
  }),
  addReaderException:()=>run(async()=>{
   const form=policyForm(),entry=form.reviewedReader;
   if(!entry||entry.componentId!==form.readerId)throw new Error('Review the reader revision first.');
   showExceptions([entry,...form.predicateExceptions]);
   set('reviewedReader',null);set('readerSummary','');set('outcome','Save limits and security to apply this exception.');
  }),
  removeReaderException:()=>run(async()=>{
   const form=policyForm();
   showExceptions(form.predicateExceptions.filter(row=>exceptionLabel(row)!==form.approvedReader));
   set('outcome','Save limits and security to remove the exception.');
  }),
  removeNamespaceSecurity:()=>run(async()=>{const form=draft().getFormData();if(form.canEdit!==true)throw new Error('Namespace administrator role is required.');const result=record(await call('settings_update',{name:form.name,input:{etag:form.etag,removeKeys:['security'],settings:{}}}));draft().setFormData({values:{...form,etag:result.etag,predicatePackageRows:[],requireSecurityPredicate:false,requireInternalComponents:false,outcome:'Security settings removed.'}});showExceptions([]);set('reviewedReader',null);set('readerSummary','');await refresh();}),
  removeNamespaceResourceLimits:()=>run(async()=>{const form=draft().getFormData();if(form.canEdit!==true)throw new Error('Namespace administrator role is required.');const result=record(await call('settings_update',{name:form.name,input:{etag:form.etag,removeKeys:['resourceLimits'],settings:{}}}));draft().setFormData({values:{...form,etag:result.etag,maxBytesProcessed:'',maxReferencedTables:'',maxReturnedRows:'',outcome:'Resource limits removed.'}});await refresh();}),
  saveNamespacePolicies:()=>run(async()=>{
   const form=draft().getFormData();if(form.canEdit!==true)throw new Error('Namespace settings require the namespace administrator role.');
   const threshold=(value,label)=>{if(value==null||value==='')return undefined;const number=Number(value);if(!Number.isSafeInteger(number)||number<0)throw new Error(label+' must be a nonnegative whole number.');return number;};
   const settings={security:{predicateExceptions:form.predicateExceptions||[],predicatePackages:[...new Set((form.predicatePackageRows||[]).map(row=>{const value=String(row?.packagePath||'').trim();if(!value)throw new Error('Enter a package path or remove its empty row.');return value;}))],requireSecurityPredicate:Boolean(form.requireSecurityPredicate),requireInternalComponents:Boolean(form.requireInternalComponents)},resourceLimits:{maxBytesProcessed:threshold(form.maxBytesProcessed,'Bytes processed'),maxReferencedTables:threshold(form.maxReferencedTables,'Referenced tables'),maxReturnedRows:threshold(form.maxReturnedRows,'Returned rows')}};
   await call('settings_update',{name:form.name,input:{etag:form.etag,settings}});await refresh();
  }),
  saveNamespace:()=>run(async()=>{
   const form=draft().getFormData();
   if(form.canManage===false)throw new Error('This namespace is read-only.');
   if(form.reportTab){
    if(!form.editReports||!form.reportLoaded)throw new Error('Reporting is read-only.');
    const handler=(form.reportHandler||'').trim();
    const reporting={enabled:!!form.reportEnabled,toolPrefix:(form.reportPrefix||'').trim(),handler:handler===defaultHandler?'':handler,
     tools:{list:form.reportList||'list_reports',describe:form.reportDescribe||'describe_report',run:form.reportRun||'run_report'}};
    if(new Set(toolNames(form).map(name=>name.toLowerCase())).size!==3)throw new Error('Choose unique published report tool names.');
    await call('settings_update',{name:form.name,input:{etag:form.etag,settings:{reporting}}});await refresh();return;
   }
   const name=(form.name||'').trim(),title=(form.title||'').trim();
   if((!form.editing&&!/^[a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*$/.test(name))||!title)throw new Error('Enter a title and a lowercase dot-separated namespace such as inventory or delivery.forecasting.');
   const roles=roleValues(form.viewerRoleRows||[],'viewer');
   const managers=roleValues(form.managerRoleRows||[],'manager');
   if(managers.includes('*'))throw new Error('Enter a specific manager role; * is not allowed.');
   const auditViewers=roleValues(form.auditViewerRoleRows||[],'audit viewer');
   if(auditViewers.includes('*'))throw new Error('Enter a specific audit viewer role.');
   const port=Number(form.mcpPort);
   if(form.mcpEnabled&&(!Number.isInteger(port)||port<0||port>65535))throw new Error('Enter an MCP port from 0 to 65535.');
   const input={title,description:(form.description||'').trim(),visibility:form.visibility,allowedRoles:roles,managerRoles:managers,auditViewerRoles:auditViewers,mcpEnabled:Boolean(form.mcpEnabled),mcpPort:Number.isInteger(port)&&port>=0&&port<=65535?port:0};
   if(form.editing)await call('update',{name,input:{...input,status:form.status,etag:form.etag}});
   else await call('create',{name,...input});
   refresh();
  }),
  reloadNamespace:()=>run(async()=>{const form=draft().getFormData();edit(record(await call('get',{name:form.name})));}),
  confirmDeleteNamespace:()=>run(async()=>{
   const row=ds('namespaces').peekSelection()?.selected;if(!row)throw new Error('Select a namespace.');
   if(row.canManage===false)throw new Error('This namespace is read-only.');
   draft().setFormData({values:{...row,outcome:'Deletion is blocked while a component belongs to this namespace.'}});
   context.handlers.window.openDialog({context:context.Context('namespace_draft'),execution:{args:['namespace-delete']}});
  }),
  deleteNamespace:()=>run(async()=>{const form=draft().getFormData();await call('delete',{name:form.name,etag:form.etag});await refresh();}),
  searchNamespaces:()=>run(async()=>{const filter=ds('namespace_filter').getFormData();ds('namespaces').setInputParameters({query:(filter.query||'').trim(),status:filter.status||'',offset:0});await refresh();}),
 };
})()
