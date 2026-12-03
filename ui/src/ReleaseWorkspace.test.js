import assert from 'node:assert/strict';
import test from 'node:test';
import {StudioAPI} from './studioApi.js';

const namespaceId='a'.repeat(64);
const namespace='sales';
const methods=['releases/list','releases/candidates','releases/publish','releases/promote','releases/history'];

test('Data Studio requires ready runtime status and all five release tools, cached for the selected namespace',async()=>{
  const api=new StudioAPI({mode:'development',apiBaseURL:'http://studio.test',development:{subject:'fixture'}});
  api.setNamespace(namespaceId);
  let reads=0,statusReads=0;
  api.getRuntimeStatus=async()=>{statusReads++;return {releasesAvailable:true,releaseNamespace:namespace};};
  api.listReleaseTools=async()=>{reads++;return methods.map(name=>({name}));};
  assert.equal(await api.supportsReleases(namespace),true);
  assert.equal(await api.supportsReleases(namespace),true);
  assert.equal(reads,1);
  assert.equal(statusReads,1);
  api.setNamespace('b'.repeat(64));
  api.listReleaseTools=async()=>{reads++;return methods.slice(0,4).map(name=>({name}));};
  assert.equal(await api.supportsReleases(namespace),false);
  assert.equal(reads,2);
  assert.equal(statusReads,2);
});

test('static release tools do not expose the UI without manager readiness or for another namespace',async()=>{
  const api=new StudioAPI({mode:'development',apiBaseURL:'http://studio.test',development:{subject:'fixture'}});
  api.setNamespace(namespaceId);
  let tools=0;
  api.listReleaseTools=async()=>{tools++;return methods.map(name=>({name}));};
  api.getRuntimeStatus=async()=>({releasesAvailable:false});
  assert.equal(await api.supportsReleases(namespace),false);
  assert.equal(tools,0);
  api.setNamespace('b'.repeat(64));
  api.getRuntimeStatus=async()=>({releasesAvailable:true,releaseNamespace:'other'});
  assert.equal(await api.supportsReleases(namespace),false);
  assert.equal(tools,0);
  api.setNamespace('c'.repeat(64));
  api.getRuntimeStatus=async()=>({releasesAvailable:true,releaseNamespace:''});
  assert.equal(await api.supportsReleases(namespace),true);
  assert.equal(tools,1);
});

test('release discovery reads the authenticated SDK MCP catalog for the selected namespace',async()=>{
  const sent=[];
  const api=new StudioAPI({mode:'authenticated',apiBaseURL:'http://studio.test'},{fetcher:async(url,init)=>{
    sent.push({url,init});return Response.json({jsonrpc:'2.0',id:1,result:{tools:methods.map(name=>({name}))}});
  }});
  api.setNamespace(namespaceId);
  assert.deepEqual((await api.listReleaseTools()).map(item=>item.name),methods);
  assert.equal(sent[0].url,'http://studio.test/v1/studio/sdk-mcp/mcp');
  assert.equal(sent[0].init.headers['X-Studio-Namespace'],namespaceId);
  assert.equal(sent[0].init.credentials,'include');
  assert.equal(JSON.parse(sent[0].init.body).method,'tools/list');
});

test('Data Studio release requests use authenticated MCP with selected namespace ID header and DTO name only',async()=>{
  const sent=[];
  const api=new StudioAPI({mode:'development',apiBaseURL:'http://studio.test',development:{subject:'fixture'}},{nativeCallTool:async(method,input,options)=>{sent.push({method,input,headers:options.headers});return {channels:[]};}});
  api.setNamespace(namespaceId);
  const result=await api.callReleaseTool('releases/list',{namespace});
  assert.deepEqual(result,{channels:[]});
  assert.equal(sent[0].method,'releases/list');
  assert.deepEqual(sent[0].input,{namespace});
  assert.equal(sent[0].headers['X-Studio-Namespace'],namespaceId);
  await assert.rejects(()=>api.callReleaseTool('unrelated/delete',{namespace}),/Unsupported release operation/);
});

test('Data Studio cookie-mode release request uses the existing MCP tools/call endpoint',async()=>{
  const calls=[];
  const api=new StudioAPI({mode:'authenticated',apiBaseURL:'http://studio.test'},{fetcher:async(url,init)=>{
    calls.push({url,init});
    return Response.json({jsonrpc:'2.0',id:1,result:{structuredContent:{channels:[]}}});
  }});
  api.setNamespace(namespaceId);
  assert.deepEqual(await api.callReleaseTool('releases/list',{namespace}),{channels:[]});
  assert.equal(calls[0].url,'http://studio.test/v1/studio/sdk-mcp/mcp');
  assert.equal(calls[0].init.headers['Mcp-Name'],'releases/list');
  assert.equal(calls[0].init.headers['X-Studio-Namespace'],namespaceId);
  assert.equal(calls[0].init.credentials,'include');
  assert.deepEqual(JSON.parse(calls[0].init.body).params.arguments,{namespace});
});

test('release policy choices use the existing named-policy API without changing Security list',async()=>{
  const calls=[];
  const choice={resource:{tenant:'tenant',kind:'policy',id:'account/verified/readers',version:'logical'},revision:3,displayName:'Readers'};
  const api=new StudioAPI({mode:'development',apiBaseURL:'http://studio.test',development:{subject:'fixture'}},{nativeCallTool:async(method,input)=>{
    calls.push([method,input]);
    return {policies:[choice]};
  }});
  api.setNamespace(namespaceId);
  assert.deepEqual(await api.listReleasePolicies(),[choice]);
  assert.deepEqual(await api.listNamedPolicies(),[choice]);
  assert.deepEqual(calls,[
    ['authz.sdk.namedPolicies.manage',{operation:'releaseChoices'}],
    ['authz.sdk.namedPolicies.manage',{operation:'list'}],
  ]);
  api.nativeCallTool=async()=>({});
  assert.deepEqual(await api.listReleasePolicies(),[]);
  api.nativeCallTool=async()=>({policies:null});
  await assert.rejects(()=>api.listReleasePolicies(),/Release policy choices are unavailable/);
});


test('global release calls require explicit workspace-global capability and preserve the selected namespace header',async()=>{
  let supported=false;
  const calls=[];
  const api=new StudioAPI({mode:'authenticated',apiBaseURL:'http://studio.test'},{
    nativeCallTool:async(method,input,options)=>{calls.push({method,input,headers:options.headers});return {channels:[]};},
  });
  api.setNamespace(namespaceId);
  api.getRuntimeStatus=async()=>({releasesAvailable:true,releaseNamespace:namespace,workspaceGlobalReleases:supported});
  let wireScope=false;
  api.listReleaseTools=async()=>methods.map(name=>({name,inputSchema:{properties:wireScope ? {scope:{type:'string',enum:['namespace','global']},sourceNamespace:{type:'string'}} : {}}}));
  const input={namespace,scope:'global'};
  await assert.rejects(()=>api.callReleaseTool('releases/list',input),/Explicit release scopes are unavailable/);
  assert.equal(calls.length,0);
  supported=true;
  api.setNamespace('c'.repeat(64));
  await assert.rejects(()=>api.callReleaseTool('releases/publish',{...input,name:'old-schema'}),/Explicit release scopes are unavailable/);
  assert.equal(calls.length,0);
  wireScope=true;
  api.setNamespace('b'.repeat(64));
  assert.equal(await api.supportsWorkspaceGlobalReleases(namespace),true);
  await api.callReleaseTool('releases/list',input);
  assert.deepEqual(calls[0].input,input);
  assert.equal(calls[0].headers['X-Studio-Namespace'],'b'.repeat(64));
});
