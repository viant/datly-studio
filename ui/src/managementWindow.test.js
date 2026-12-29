import {test} from 'node:test';
import assert from 'node:assert/strict';
import {managementWindowMetadata, managementWindowTransport, subscribeManagementOperations} from './managementWindow.js';
const actions = {code: '({save:()=>context.Context("draft").handlers.dataSource.getFormData()})'};
const source = {id: 'rows', backend: {kind: 'mcp_tool', method: 'studio.sdk.connectors.list', service: 'mcp://datastudio/admin'}, selectors: {data:'items'}};
const window = {windowKey:'connectors', actions, dataSource:{rows:{cardinality:'collection'}}, view:{content:{id:'canonical-table'}}};
const envelope = {schemaVersion:3,format:'window.references',targets:[{target:{platform:'web',formFactor:'desktop'},variant:'desktop'}],variants:{desktop:{window,dataSources:{rows:source}}}};
test('uses the published layout and action objects without a screen-specific transformation',()=>{
 const metadata=managementWindowMetadata(envelope);
 assert.equal(metadata.view,window.view);
 assert.equal(metadata.actions,actions);
 assert.deepEqual(metadata.dataSource.rows,{...source,cardinality:'collection'});
 assert.equal(window.dataSource.rows.backend,undefined);
 assert.throws(()=>managementWindowMetadata(envelope,{platform:'ios',formFactor:'phone'}),/no matching target/);
});
test('forwards exact authored SDK method and paging/filter input to the host SDK',async()=>{
 const calls=[];const page={items:[{name:'warehouse'}]};
 const transport=managementWindowTransport({invoke:async(...args)=>{calls.push(args);return page;}},managementWindowMetadata(envelope));
 assert.equal(await transport({dataSourceRef:'rows',options:{inputParameters:{offset:25,limit:25,query:'warehouse'}}}),page);
 assert.deepEqual(calls,[['connectors.list',{offset:25,limit:25,query:'warehouse'}]]);
 await assert.rejects(()=>transport({dataSourceRef:'other'}),/Unknown/);
});
test('uses the native MCP adapter when configured, with no HTTP fallback',async()=>{
 const calls=[];
 const transport=managementWindowTransport({nativeCallTool:()=>{},nativeRequest:async(...args)=>{calls.push(args);return {items:[]};},invoke:()=>{throw new Error('HTTP fallback');}},managementWindowMetadata(envelope));
 await transport({dataSourceRef:'rows'});
 assert.deepEqual(calls,[[null,'connectors.list',{}]]);
});

test('a host adapter invokes its own catalog tool without changing the shared definition',async()=>{
 const metadata=managementWindowMetadata(envelope);metadata.dataSource.rows={...source,backend:{kind:'mcp_tool',method:'resources/list',service:'mcp://example/catalog'}};
 const calls=[];const api={invokeManagementTool:async(...args)=>{calls.push(args);return {resources:[]};},invoke:()=>{throw new Error('SDK fallback is forbidden');}};
 const transport=managementWindowTransport(api,metadata);
 await transport({dataSourceRef:'rows',options:{inputParameters:{namespace:'example',kind:'style'}}});
 assert.deepEqual(calls,[['resources/list',{namespace:'example',kind:'style'},{signal:undefined}]]);
});

test('runtime catalog metadata uses the namespace-scoped MCP protocol adapter',async()=>{
 const metadata=managementWindowMetadata(envelope);
 metadata.dataSource.tools={id:'tools',backend:{kind:'mcp_protocol',service:'runtime',method:'tools/list'}};
 let calls=0;
 const transport=managementWindowTransport({listMCPTools:async()=>{calls++;return [{name:'reader.read'}];}},metadata);
 assert.deepEqual(await transport({dataSourceRef:'tools'}),{tools:[{name:'reader.read'}]});
 assert.equal(calls,1);
 metadata.dataSource.tools.backend.method='tools/call';
 await assert.rejects(()=>transport({dataSourceRef:'tools'}),/Unsupported management MCP catalog/);
 metadata.dataSource.tools.backend.method='tools/list';metadata.dataSource.tools.backend.service='untrusted';
 await assert.rejects(()=>transport({dataSourceRef:'tools'}),/Unsupported management MCP catalog/);
});


test('successful mutations notify other windows for the same API and unsubscribe cleanly',async()=>{
 const api={invoke:async()=>({})},other={invoke:async()=>({})};
 const origin={},calls=[];
 const stop=subscribeManagementOperations(api,operation=>calls.push(operation));
 const stopSelf=subscribeManagementOperations(api,()=>assert.fail('originating window notified'),origin);
 const stopOther=subscribeManagementOperations(other,()=>assert.fail('another API notified'));
 const metadata={dataSource:{save:{backend:{kind:'mcp_tool',method:'studio.sdk.connectors.update'}}}};
 const transport=managementWindowTransport(api,metadata,undefined,origin);
 await transport({dataSourceRef:'save'});
 assert.deepEqual(calls,['connectors.update']);
 stop();stopSelf();stopOther();
 await transport({dataSourceRef:'save'});
 assert.deepEqual(calls,['connectors.update']);
});
test('failed writes do not invalidate other windows',async()=>{
 const api={invoke:async()=>{throw new Error('write failed');}};
 const stop=subscribeManagementOperations(api,()=>assert.fail('failed write notified'));
 const transport=managementWindowTransport(api,{dataSource:{save:{backend:{kind:'mcp_tool',method:'studio.sdk.connectors.update'}}}});
 await assert.rejects(()=>transport({dataSourceRef:'save'}),/write failed/);stop();
});

test('component access reads the selected namespace release inventory without forwarding an injected scope',async()=>{
 const calls=[];
 const api={callReleaseTool:async(...args)=>{calls.push(args);return {channels:[]}}};
 const transport=managementWindowTransport(api,{dataSource:{releases:{backend:{kind:'mcp_tool',method:'releases/list'}}}});
 await assert.rejects(()=>transport({dataSourceRef:'releases'}),/namespace/);
 await transport({dataSourceRef:'releases',options:{inputParameters:{namespace:'demo',componentId:'reader',scope:'global',actor:'forged'}}});
 assert.deepEqual(calls,[['releases/list',{namespace:'demo',componentId:'reader'}]]);
});

test('component assignment preserves explicit public audience and namespace scope', async () => {
 const calls=[];
 const api={callReleaseTool:async(...args)=>{calls.push(args);return {status:'active'}}};
 const ref='workbench_revision_publish';
 const transport=managementWindowTransport(api,{dataSource:{[ref]:{backend:{kind:'mcp_tool',method:'releases/publish'}}}});
 const input={namespace:'demo',scope:'namespace',name:'community',description:'Community',public:true,policies:[],expectedRevision:1,roots:[{uri:'component://demo/reader',kind:'component',version:2,hash:'two'}]};
 await transport({dataSourceRef:ref,options:{inputParameters:{...input,actor:'not-forwarded'}}});
 assert.deepEqual(calls,[['releases/publish',input]]);
});
