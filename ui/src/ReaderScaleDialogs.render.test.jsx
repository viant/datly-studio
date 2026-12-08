import React from 'react';
import {test,expect,vi} from 'vitest';
import {render,screen,waitFor,within,fireEvent} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {ContractWorkspace} from './ContractWorkspace.jsx';
import ManagementWindowRuntime from './ManagementWindowRuntime.jsx';
import {managementResourceFixture,managementWindowFixture} from './managementWindowFixture.js';
let serial=0;
function structure(){return {declarations:Array.from({length:240},(_,index)=>({parameter:{name:'Input'+index,typeExpr:'[]int',source:{kind:'query',name:'field_'+index}},predicates:[{ordinal:0,predicate:{group:index%2,name:'in',args:['v','field_'+index]}}]})),availablePredicates:['equal','in','not_in','expr','handler'],component:{rootView:{name:'reader',namespace:'records',columns:[{name:'ID',source:'c.id'}],relations:[]}},views:[{name:'records'}],predicateExpansions:[{group:0,view:'records',operator:'AND'},{group:1,view:'records',operator:'AND'}],predicateCompositions:[{view:'records',occurrence:0,editable:true,buildKeyword:'WHERE',terms:[{operator:'AND',connector:'AND',groups:[0]},{operator:'AND',connector:'AND',groups:[1]}]}]};}
function fixture(body=structure()){
 const inspection={version:{versionNo:1,sourceRevision:9,state:'draft'},capabilities:{canEdit:true,canRun:true},structure:body};
 const api={readManagementResource:vi.fn(async uri=>managementResourceFixture(uri.split('/').at(-1))),fetchMCPDataSource:vi.fn(async(source,input)=>{
  if(source.backend.method==='studio.sdk.versions.inspect')return inspection;
  if(source.backend.method==='studio.sdk.versions.builder')return {applied:true,inspection:{...inspection,version:{...inspection.version,sourceRevision:10}}};
  if(source.backend.method==='studio.sdk.authorization_predicates.types')return {items:[{packagePath:'example.com/iam',typeName:'VendorRead'}]};
  if(source.backend.method==='studio.sdk.authorization_predicates.list')return {items:[
   {name:'iam.vendor.read',title:'Vendor access',packagePath:'example.com/iam',typeName:'VendorRead',linked:true,status:'active'},
   {name:'other.read',title:'Other namespace',packagePath:'example.com/other',typeName:'OtherRead',linked:true,status:'active'},
  ]};
  return {items:[]};
 })};return {api,inspection};
}
const choose=async(user,label,name)=>{await user.click(screen.getByRole('button',{name:label,exact:true}));await user.click(await screen.findByRole('menuitem',{name,exact:true}));};
test('Forge catalog pages and searches 240 predicates without rendering every row',async()=>{
 const body=structure(),user=userEvent.setup();render(<ContractWorkspace api={{}} selection={{type:'input'}} structure={body} root={body.component.rootView} canEdit activeInputTab="predicates" onInputTab={vi.fn()} onClear={vi.fn()} onApply={vi.fn()}/>);
 expect(screen.getByText('1–25 of 240')).toBeTruthy();expect(screen.queryByText('Input239')).toBeNull();await user.type(screen.getByRole('textbox',{name:'Search predicates',exact:true}),'field_239');expect(await screen.findByText('Input239')).toBeTruthy();
});
test('Forge Boolean composition edits remain separate from individual predicates',async()=>{
 const user=userEvent.setup(),{api}=fixture();render(<ManagementWindowRuntime api={api} uri="window://datastudio/reader-composition" instanceKey={'composition-scale-'+(++serial)} parameters={{reportId:'reader',versionNo:1}} onComplete={vi.fn()}/>);
 const composition=await screen.findByRole('region',{name:'records predicate composition 1'});await user.selectOptions(within(composition).getByLabelText('Combine operator for stage 2'),'OR');await user.selectOptions(within(composition).getByLabelText('SQL attachment'),'AND');await user.click(within(composition).getByRole('button',{name:'Save composition'}));
 await waitFor(()=>expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1]).toEqual({reportId:'reader',versionNo:1,command:{expectedSourceRevision:9,operation:{type:'updatePredicateComposition',predicateComposition:{view:'records',occurrence:0,buildKeyword:'AND',terms:[{operator:'AND',connector:'AND',groups:[0]},{operator:'OR',connector:'AND',groups:[1]}]}}}});
});
test('Forge required authorization assignment uses an active MCP catalog identity',async()=>{
 const user=userEvent.setup(),{api}=fixture();render(<ManagementWindowRuntime api={api} uri="window://datastudio/reader-predicate" instanceKey={'security-predicate-'+(++serial)} parameters={{reportId:'reader',versionNo:1,field:'Input1'}} onComplete={vi.fn()}/>);
 await screen.findByLabelText('Predicate',{exact:true});await choose(user,'Predicate','Authorization');
 const security=await screen.findByLabelText('Security predicate',{exact:true});
 await waitFor(()=>expect(security.disabled).toBe(false));
 await user.click(security);
 expect(screen.queryByRole('menuitem',{name:/Other namespace/})).toBeNull();
 await user.click(await screen.findByRole('menuitem',{name:'Vendor access — example.com/iam.VendorRead',exact:true}));const args=['Alias','record','PermissionColumn','owner_id','Enabled',false,'Limit',0];fireEvent.change(await screen.findByLabelText('Handler arguments (JSON array)',{exact:true}),{target:{value:JSON.stringify(args)}});await user.click(screen.getByRole('button',{name:'Save predicate',exact:true}));
 await waitFor(()=>expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation).toEqual({type:'addFieldPredicate',predicate:{field:'Input1',occurrence:0,view:'records',name:'handler',args:['example.com/iam.VendorRead'],handlerArgs:args,auth:true,group:0,combineOperator:'AND',groupOperator:'AND',applyWhenAbsent:true}});
});
test('Forge request input kinds support whole-body values and trusted zero constants',async()=>{
 const user=userEvent.setup(),{api}=fixture();const view=render(<ManagementWindowRuntime api={api} uri="window://datastudio/reader-input" instanceKey={'body-'+(++serial)} parameters={{reportId:'reader',versionNo:1}} onComplete={vi.fn()}/>);await user.type(await screen.findByLabelText('Input name',{exact:true}),'Payload');await choose(user,'Kind','body');await user.click(screen.getByRole('button',{name:'Save input',exact:true}));await waitFor(()=>expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation.field).toMatchObject({name:'Payload',sourceKind:'body',sourceName:''});view.unmount();
 const next=fixture({declarations:[{parameter:{name:'TenantID',typeExpr:'int',source:{kind:'const',name:'TenantID'},value:'7'}}]});render(<ManagementWindowRuntime api={next.api} uri="window://datastudio/reader-input" instanceKey={'constant-'+(++serial)} parameters={{reportId:'reader',versionNo:1,inputName:'TenantID',mode:'constant'}} onComplete={vi.fn()}/>);const value=await screen.findByLabelText('Authored default',{exact:true});await user.clear(value);await user.type(value,'0');await user.click(screen.getByRole('button',{name:'Save input',exact:true}));await waitFor(()=>expect(next.api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));expect(next.api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation.field).toMatchObject({existingName:'TenantID',sourceKind:'const',value:'0',updateValue:true});
});
test('Forge output/view rename retains the output binding through the SDK',async()=>{
 const user=userEvent.setup(),{api}=fixture({declarations:[{parameter:{name:'Records',typeExpr:'[]*Record',source:{kind:'output',name:'view'}}}]});render(<ManagementWindowRuntime api={api} uri="window://datastudio/reader-output" instanceKey={'output-view-'+(++serial)} parameters={{reportId:'reader',versionNo:1,outputName:'Records'}} onComplete={vi.fn()}/>);const name=await screen.findByLabelText('Output name',{exact:true});await user.clear(name);await user.type(name,'Items');await user.click(screen.getByRole('button',{name:'Save output',exact:true}));await waitFor(()=>expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation).toEqual({type:'updateOutputField',field:{existingName:'Records',name:'Items',type:'[]*Record',sourceKind:'output',sourceName:'view'}});
});

test('Add predicate creates a typed Date range input and attaches the fully qualified handler',async()=>{
 const user=userEvent.setup(),handler='github.com/viant/datly/runtime/predicate.DateRange',inputType='*'+handler+'Input';
 const {api}=fixture({...structure(),declarations:[],linkedFilters:[{handler,inputType,label:'Date range',description:'Use DateColumn for dates.'}]});
 render(<ManagementWindowRuntime api={api} uri="window://datastudio/reader-predicate" instanceKey={'range-'+(++serial)} parameters={{reportId:'reader',versionNo:1}} onComplete={vi.fn()}/>);
 await screen.findByLabelText('Predicate',{exact:true});
 await choose(user,'Predicate','Linked filter');
 await choose(user,'Custom predicate','Date range');
 expect((await screen.findByLabelText('Filter options')).value).toBe('Use DateColumn for dates.');
 await user.type(screen.getByLabelText('Input name',{exact:true}),'Window');
 await user.type(screen.getByLabelText('JSON body field',{exact:true}),'window');
 fireEvent.change(screen.getByLabelText('Handler arguments (JSON array)',{exact:true}),{target:{value:'["Alias","r","DateColumn","event_date"]'}});
 await user.click(screen.getByRole('button',{name:'Save predicate',exact:true}));
 await waitFor(()=>expect(api.fetchMCPDataSource.mock.calls.some(([source])=>source.backend.method==='studio.sdk.versions.builder')).toBe(true));
 expect(api.fetchMCPDataSource.mock.calls.find(([source])=>source.backend.method==='studio.sdk.versions.builder')[1].command.operation).toMatchObject({
  type:'batch',operations:[
   {type:'addField',field:{name:'Window',type:inputType,sourceKind:'body',sourceName:'window',required:true}},
   {type:'addFieldPredicate',predicate:{field:'Window',name:'handler',args:[handler],handlerArgs:['Alias','r','DateColumn','event_date']}},
  ],
 });
});
