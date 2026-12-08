(() => {
 const ds=id=>context.Context(id).handlers.dataSource;
 const draft=()=>ds('predicate_editor_draft').getFormData()||{};
 const set=values=>ds('predicate_editor_draft').setFormData({values:{...draft(),...values}});
 const host=()=>context.services?.hostWindow||{},params=()=>(context.windowState?.parameters||{});
 const record=result=>{const value=result?.rows??result?.data??result;return Array.isArray(value)?value[0]:value;};
 const call=async(ref,parameters)=>record(await ds(ref).fetchRecords({parameters}));
 const rows=(ref,items)=>ds(ref).setCollection((items||[]).map((item,index)=>({id:item.id??item.name??String(index),...item})));
 const newInput='__new_filter_input__';
 const handlerName=item=>`${item.packagePath}.${item.typeName}`;
 let inspection,views=[],inputs=[],busy=false,authorizationTypes=null,authorizationTypesRequest;
 const linkedFilters=new Map();
 const loadAuthorizationTypes=()=>{
  authorizationTypesRequest??=call('predicate_types',{namespaceId:params().namespaceId}).catch(error=>{
   authorizationTypesRequest=null;
   throw error;
  });
  return authorizationTypesRequest;
 };
 const inputChoices=filter=>rows('predicate_inputs',[
  ...(filter?.inputType?[{name:newInput,label:'New typed input'}]:[]),
  ...inputs.map(item=>({name:item.parameter.name,label:item.parameter.name})),
 ]);
 const run=async action=>{if(busy)return false;busy=true;host().setBusy?.(true);set({saving:true,outcome:''});try{await action();return true;}catch(error){set({outcome:error.message});return false;}finally{busy=false;set({saving:false});host().setBusy?.(false);}};
 const single=name=>['expr','literal_in','multi_in','multi_not_in','when_present','when_not_present'].includes(name);
 const handlerDefaults=predicate=>{
  const values=predicate?.name==='handler'?[...(predicate.args||[]).slice(1),...(predicate.handlerArgs||[])]:[];
  return {predicateHandlerArgs:values.length?JSON.stringify(values):'',predicateHadHandlerArgs:values.length>0};
 };
 const handlerArguments=form=>{
  const text=String(form.predicateHandlerArgs||'').trim();
  if(!text)return form.predicateHadHandlerArgs?[]:undefined;
  let values;try{values=JSON.parse(text);}catch{throw new Error('Enter handler arguments as a JSON array.');}
  if(!Array.isArray(values)||values.some(value=>value!==null&&typeof value!=='string'&&typeof value!=='boolean'&&!Number.isSafeInteger(value)))throw new Error('Handler arguments support only strings, booleans, integers, and null.');
  return values;
 };
 const dimensions=()=>rows('predicate_dimensions',(views.find(view=>view.name===draft().predicateView)?.node.columns||[]).map(column=>({name:column.source||column.name,label:column.source&&column.source!==column.name?`${column.name} (${column.source})`:column.name})));
 const apply=async operation=>{if(!draft().canEdit||draft().locked)throw new Error('This predicate is read-only. Required authorization uses the privileged workflow.');const result=await call('predicate_apply',{reportId:params().reportId,versionNo:params().versionNo,command:{expectedSourceRevision:draft().sourceRevision,operation}});if(!result?.applied)throw new Error(result?.inspection?.diagnostics?.map(item=>item.message).join('\n')||'Datly rejected this predicate change.');await host().complete({result,close:true});};
 return {
  initialize:async()=>{set({loading:true});try{
   inspection=await call('predicate_inspect',{reportId:params().reportId,versionNo:params().versionNo,discoverColumns:true});views=[];
   const visit=node=>{if(!node)return;const name=node.namespace||node.name;views.push({name,label:node.name&&node.name!==name?`${node.name} (${name})`:name,node});for(const relation of node.relations||[])visit(relation.view);};visit(inspection.structure?.component?.rootView);
   inputs=(inspection.structure?.declarations||[]).filter(item=>item.parameter?.source?.kind!=='output');
   inputChoices();
   rows('predicate_views',views);
   let selected;
   for(const input of inputs)for(const item of input.predicates||[])if(`${input.parameter.name}:${item.ordinal}`===params().predicateID)selected={field:input.parameter.name,occurrence:item.ordinal,predicate:item.predicate};
   if(params().predicateID&&!selected)throw new Error('The predicate no longer exists. Close this editor and refresh.');
   rows('predicate_names',[
    ...(inspection.structure?.availablePredicates||[]).map(name=>({name,label:name==='handler'?'Linked filter':name})),
    ...(!selected&&inputs.length?[{name:'authorization',label:'Authorization'}]:[]),
   ]);
   for (const filter of inspection.structure?.linkedFilters || []) linkedFilters.set(filter.handler,filter);
   const p=selected?.predicate,expansions=p?(inspection.structure.predicateExpansions||[]).filter(item=>item.group===p.group):[];
   ds('predicate_editor_draft').setFormData({values:{loading:false,saving:false,canEdit:inspection.capabilities?.canEdit!==false&&inspection.version.state==='draft',sourceRevision:inspection.version.sourceRevision,editing:Boolean(selected),securityName:'',locked:p?.auth===true||p?.group===99,field:selected?.field||params().field||inputs[0]?.parameter.name||'',occurrence:selected?.occurrence||0,predicateName:p?.name||'equal',predicateView:expansions[0]?.view||views[0]?.name||'',expansionViews:expansions.map(item=>item.view),predicateArgs:(p?.args||[]).join(', '),predicateAlias:p?.args?.[0]||'',predicateDimension:p?.args?.[1]||'',predicateHandler:p?.name==='handler'?p.args?.[0]||'':'',predicateHelp:linkedFilters.get(p?.args?.[0])?.description||'',newInputName:'',newInputSource:'',...handlerDefaults(p),predicateGroup:p?.group??1,predicateOperator:expansions[0]?.operator||'AND',predicateAbsent:p?.applyWhenAbsent===true,outcome:p?.auth===true||p?.group===99?'Required authorization predicates are read-only in ordinary filter authoring.':''}});dimensions();
   const handlers=[...linkedFilters.values()].map(filter=>({name:filter.handler,label:filter.label}));
   const current=draft().predicateHandler;
   if(current&&!linkedFilters.has(current))handlers.push({name:current,label:current});
   rows('predicate_handlers',handlers);
   try{
    const available=await loadAuthorizationTypes();
    authorizationTypes=new Set((available?.items||[]).map(handlerName));
    for(const item of available?.items||[]){
     const name=handlerName(item);
     if(!handlers.some(handler=>handler.name===name))handlers.push({name,label:`${item.typeName} — ${item.packagePath}`});
    }
    rows('predicate_handlers',handlers);
   }catch(error){if(draft().predicateName==='authorization')set({outcome:'Authorization predicate lookup unavailable. Select another predicate and retry.'});}
  }catch(error){set({loading:false,canEdit:false,outcome:error.message});}},
  close:()=>draft().saving?false:host().close(),
  changePredicate:async()=>{
   const p=draft();
   if(p.predicateName==='handler'){
    const filter=linkedFilters.get(p.predicateHandler);
    inputChoices(p.editing?null:filter);
    return;
   }
   inputChoices();
   set({field:p.field===newInput?inputs[0]?.parameter.name||'':p.field,outcome:''});
   if(p.predicateName!=='authorization')return;
   await run(async()=>{
    const [available,security]=await Promise.all([
     loadAuthorizationTypes(),
     call('predicate_security_list',{status:'active',limit:200}),
    ]);
    authorizationTypes=new Set((available?.items||[]).map(handlerName));
    const templates=(security?.items||[]).filter(item=>item.linked&&item.status==='active'&&authorizationTypes.has(handlerName(item)));
    rows('predicate_security',templates.map(item=>({...item,label:item.title+' — '+handlerName(item)})));
    if(!templates.length)set({outcome:'No active authorization predicates are available in this namespace.'});
   });
  },
  changeHandler:()=>{
   const p=draft();
   const filter=linkedFilters.get(p.predicateHandler);
   inputChoices(p.editing?null:filter);
   const field=inputs.find(input=>input.parameter.name===p.field)?.parameter;
   set({predicateHelp:filter?.description||''});
   if(p.editing)return;
   if(filter?.inputType&&field?.typeExpr!==filter.inputType)set({field:newInput});
   else if(p.field===newInput&&!filter?.inputType)set({field:inputs[0]?.parameter.name||''});
  },
  changeView:()=>{dimensions();set({predicateArgs:'',predicateDimension:''});},
  changeDimension:()=>{const p=draft(),qualified=/^([A-Za-z_][\w]*)\.([A-Za-z_][\w]*)$/.exec(p.predicateDimension||'');set({predicateAlias:qualified?.[1]||p.predicateAlias,predicateArgs:qualified?`${qualified[1]}, ${qualified[2]}`:`${p.predicateAlias||''}, ${p.predicateDimension||''}`});},
  save:()=>run(async()=>{
   const p=draft();
   if(p.predicateName==='authorization'){
    if(!p.field||!p.predicateView)throw new Error('Choose an input and target view.');
    if(p.editing)throw new Error('Authorization templates are assigned as new required predicates.');
    const security=ds('predicate_security').getCollection().find(item=>item.name===p.securityName);
    if(!security?.linked||security.status!=='active'||!authorizationTypes?.has(handlerName(security)))throw new Error('Choose an active authorization predicate for this namespace.');
    const handlerArgs=handlerArguments(p);
    const compositions=(inspection.structure?.predicateCompositions||[]).filter(item=>item.view===p.predicateView);
    const where=compositions.find(item=>item.buildKeyword==='WHERE')||compositions.find(item=>item.buildKeyword==='AND');
    const group=where?.terms?.[0]?.groups?.[0]??0;
    await apply({type:'addFieldPredicate',predicate:{field:p.field,occurrence:0,view:p.predicateView,name:'handler',args:[handlerName(security)],...(handlerArgs!==undefined?{handlerArgs}:{}),auth:true,group,combineOperator:'AND',groupOperator:'AND',applyWhenAbsent:true}});
    return;
   }
   const name=p.predicateName;
   const args=name==='handler'?[p.predicateHandler]:single(name)?[p.predicateArgs]:String(p.predicateArgs||'').split(/\r?\n|,/).map(value=>value.trim()).filter(Boolean);
   const group=Number(p.predicateGroup);
   if(!p.field||!p.predicateView||!args.length||args.some(value=>!value?.trim()))throw new Error('Choose an input, target view, and arguments.');
   if(!Number.isInteger(group)||group<0||group===99)throw new Error('Choose a non-negative filter group. Group 99 is reserved for authorization.');
   const handlerArgs=name==='handler'?handlerArguments(p):undefined;
   const field=p.field===newInput?p.newInputName.trim():p.field;
   const operation={type:p.editing?'updateFieldPredicate':'addFieldPredicate',predicate:{field,occurrence:p.occurrence,view:p.predicateView,expansionViews:p.editing?p.expansionViews:undefined,name,args,...(handlerArgs!==undefined?{handlerArgs}:{}),group,combineOperator:p.editing?undefined:'AND',groupOperator:p.predicateOperator,applyWhenAbsent:p.predicateAbsent===true}};
   if(p.field!==newInput){await apply(operation);return;}
   const filter=linkedFilters.get(p.predicateHandler);
   if(p.editing||name!=='handler'||!filter?.inputType)throw new Error('Choose a filter with a declared input type.');
   if(!/^[A-Za-z][A-Za-z0-9_]*$/.test(field))throw new Error('Enter an input name using letters, digits, or underscores.');
   if(!p.newInputSource.trim())throw new Error('Enter the JSON body field for the range input.');
   await apply({type:'batch',operations:[
    {type:'addField',field:{name:field,type:filter.inputType,sourceKind:'body',sourceName:p.newInputSource.trim(),required:true}},
    operation,
   ]});
  }),
  confirmRemove:()=>context.handlers.window.openDialog({execution:{args:['remove-predicate']}}),
  remove:()=>run(()=>apply({type:'removeFieldPredicate',predicate:{field:draft().field,occurrence:draft().occurrence}})),
 };
})()
